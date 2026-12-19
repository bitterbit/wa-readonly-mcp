package wa

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// handler turns whatsmeow events into sink calls. whatsmeow calls it synchronously, so slow
// network work (group sync) runs in a goroutine.
func (c *Client) handler(ctx context.Context, cli *whatsmeow.Client, loggedOut chan<- struct{}) func(any) {
	pairing := cli.Store.ID == nil
	return func(evt any) {
		switch e := evt.(type) {
		case *events.Connected:
			admin := cli.Store.ID.ToNonAD()
			c.update(func(s *model.Status) { s.Connected, s.NeedsQR, s.AdminJID = true, false, admin.String() })
			slog.Info("wa: connected")
			if err := c.sink.SetAdmin(ctx, admin.String()); err != nil {
				slog.Warn("wa: set admin", "err", err)
			}
			go func() {
				c.syncGroups(ctx, cli)
				c.syncContacts(ctx, cli)
				// Mute and archive state lives in the regular_high app state. Re-read it in full
				// once per process start, so installs paired before Mute handling existed catch up.
				c.muteSync.Do(func() {
					if err := cli.FetchAppState(ctx, appstate.WAPatchRegularHigh, true, false); err != nil {
						slog.Warn("wa: mute/archive sync", "err", err)
					}
				})
				// Right after pairing the history is still arriving, so the next start does this.
				if !pairing {
					c.nameSync.Do(func() { c.lookupBusinessNames(ctx, cli) })
				}
			}()
		case *events.Disconnected, *events.StreamReplaced:
			c.update(func(s *model.Status) { s.Connected = false })
		case *events.LoggedOut:
			c.update(func(s *model.Status) { s.Connected, s.NeedsQR, s.AdminJID = false, true, "" })
			select {
			case loggedOut <- struct{}{}:
			default:
			}
		case *events.Message:
			c.ingest(ctx, cli, e, false)
		case *events.HistorySync:
			c.history(ctx, cli, e)
		case *events.AppStateSyncComplete:
			if e.Name == appstate.WAPatchCriticalUnblockLow { // the contact list
				c.syncContacts(ctx, cli)
			}
		case *events.Mute:
			muted := mutedNow(e.Action.GetMuted(), e.Action.GetMuteEndTimestamp(), time.Now())
			c.updateChat(ctx, pn(ctx, cli, e.JID, types.EmptyJID).String(), func(ch *model.Chat) { ch.Muted = muted })
		case *events.Archive:
			archived := e.Action.GetArchived()
			c.updateChat(ctx, pn(ctx, cli, e.JID, types.EmptyJID).String(), func(ch *model.Chat) { ch.Archived = archived })
		case *events.Contact:
			c.syncContact(ctx, cli, e.JID)
		case *events.PushName:
			c.upsertContact(ctx, model.Contact{JID: pn(ctx, cli, e.JID, e.JIDAlt).String(), PushName: e.NewPushName})
		case *events.BusinessName:
			c.upsertContact(ctx, model.Contact{JID: pn(ctx, cli, e.JID, types.EmptyJID).String(), BusinessName: e.NewBusinessName})
		}
	}
}

// ingest feeds one message to the sink. History messages are only added (with History set,
// so they never ping); their edits and deletes are already reflected in the backlog.
func (c *Client) ingest(ctx context.Context, cli *whatsmeow.Client, e *events.Message, history bool) {
	if cli.Store.ID == nil {
		return
	}
	admin := cli.Store.ID.ToNonAD()
	o, m := toModel(e, adminMatcher(admin, cli.Store.GetLID()))
	if o == opSkip || (history && o != opAdd) {
		return
	}

	info := e.Info
	sender := admin
	if !info.IsFromMe {
		sender = pn(ctx, cli, info.Sender, info.SenderAlt)
	}
	chat := info.Chat
	switch {
	case chat.IsBroadcastList(): // an incoming broadcast list message shows in the DM with the sender
		if info.IsFromMe {
			return
		}
		chat = sender
	case chat.Server == types.HiddenUserServer:
		alt := info.SenderAlt
		if info.IsFromMe {
			alt = info.RecipientAlt
		}
		chat = pn(ctx, cli, chat, alt)
	default:
		chat = chat.ToNonAD()
	}
	m.ChatJID, m.SenderJID, m.History = chat.String(), sender.String(), history

	var err error
	switch o {
	case opAdd:
		err = c.sink.AddMessage(ctx, m)
		if !info.IsFromMe && info.PushName != "" {
			c.upsertContact(ctx, model.Contact{JID: m.SenderJID, PushName: info.PushName})
		}
	case opEdit:
		err = c.sink.EditMessage(ctx, m.ChatJID, m.WAID, m.Text, m.Time)
	case opDelete:
		err = c.sink.DeleteMessage(ctx, m.ChatJID, m.WAID, m.Time)
	}
	if err != nil {
		slog.Warn("wa: storing message", "op", o, "err", err)
		return
	}
	if !history {
		c.update(func(s *model.Status) {
			if m.Time.After(s.LastMessageAt) {
				s.LastMessageAt = m.Time
			}
		})
	}
}

func (c *Client) history(ctx context.Context, cli *whatsmeow.Client, e *events.HistorySync) {
	now := uint64(time.Now().Unix())
	var msgs int
	for _, conv := range e.Data.GetConversations() {
		raw, err := types.ParseJID(conv.GetID())
		if err != nil || raw == types.StatusBroadcastJID || raw.Server == types.NewsletterServer || raw.Server == types.BroadcastServer {
			continue
		}
		alt, _ := types.ParseJID(conv.GetPnJID())
		chat := pn(ctx, cli, raw, alt)
		name := conv.GetName()
		if name == "" {
			name = conv.GetDisplayName()
		}
		c.updateChat(ctx, chat.String(), func(ch *model.Chat) {
			ch.Name = name
			ch.IsGroup = chat.Server == types.GroupServer
			ch.Muted = conv.GetMuteEndTime() > now // seconds; "forever" is a far-future value
			ch.Archived = conv.GetArchived()
		})
		for _, hm := range conv.GetMessages() {
			evt, err := cli.ParseWebMessage(raw, hm.GetMessage())
			if err != nil {
				continue
			}
			evt.Info.Chat = chat // already normalized at the conversation level
			c.ingest(ctx, cli, evt, true)
			msgs++
		}
	}
	slog.Info("wa: history sync", "type", e.Data.GetSyncType().String(), "conversations", len(e.Data.GetConversations()), "messages", msgs)
}

func (c *Client) syncGroups(ctx context.Context, cli *whatsmeow.Client) {
	groups, err := cli.GetJoinedGroups(ctx)
	if err != nil {
		slog.Warn("wa: listing groups", "err", err)
		return
	}
	isMe := adminMatcher(cli.Store.ID.ToNonAD(), cli.Store.GetLID())
	for _, g := range groups {
		createdByMe := isMe(g.OwnerJID.String()) || isMe(g.OwnerPN.String())
		c.updateChat(ctx, g.JID.String(), func(ch *model.Chat) {
			ch.Name, ch.IsGroup, ch.CreatedByMe = g.Name, true, createdByMe
		})
		members := make([]string, 0, len(g.Participants))
		for _, p := range g.Participants {
			j := p.PhoneNumber
			if j.IsEmpty() {
				j = pn(ctx, cli, p.JID, types.EmptyJID)
			}
			members = append(members, j.ToNonAD().String())
		}
		if err := c.sink.SetGroupMembers(ctx, g.JID.String(), members); err != nil {
			slog.Warn("wa: storing group members", "err", err)
		}
	}
	slog.Info("wa: groups synced", "groups", len(groups))
}

// syncContacts copies the whole contact store (filled by WhatsApp's app-state sync) to the sink.
func (c *Client) syncContacts(ctx context.Context, cli *whatsmeow.Client) {
	all, err := cli.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		slog.Warn("wa: reading contacts", "err", err)
		return
	}
	saved := 0
	for jid, ci := range all {
		ct := toContact(pn(ctx, cli, jid, types.EmptyJID), ci)
		if ct.SavedName != "" {
			saved++
		}
		c.upsertContact(ctx, ct)
	}
	slog.Info("wa: contacts synced", "contacts", len(all), "saved", saved)
}

// nameStore is implemented by *store.Store.
type nameStore interface {
	NamelessChats(ctx context.Context, ownJID string) ([]string, error)
	NamesLookedUp(ctx context.Context) error
}

// lookupBusinessNames asks WhatsApp's server, once per install, for the business names of nameless
// DMs: history sync doesn't bring them. GetUserInfo reports each name as an events.BusinessName.
// An error ends the run, and the next start tries again.
func (c *Client) lookupBusinessNames(ctx context.Context, cli *whatsmeow.Client) {
	st, ok := c.sink.(nameStore)
	if !ok {
		return
	}
	chats, err := st.NamelessChats(ctx, cli.Store.ID.ToNonAD().String())
	if err != nil {
		slog.Warn("wa: listing nameless chats", "err", err)
		return
	}
	if len(chats) == 0 {
		return
	}
	slog.Info("wa: looking up business names", "chats", len(chats))
	for batch := range slices.Chunk(chats, 20) {
		var jids []types.JID
		for _, s := range batch {
			if j, err := types.ParseJID(s); err == nil {
				jids = append(jids, j)
			}
		}
		if _, err := cli.GetUserInfo(ctx, jids); err != nil {
			slog.Warn("wa: business name lookup stopped; the next start retries", "err", err)
			return
		}
		pause(ctx, 20*time.Second) // WhatsApp answers 429 (rate-overlimit) to a faster pace
	}
	if err := st.NamesLookedUp(ctx); err != nil {
		slog.Warn("wa: storing business name lookup", "err", err)
		return
	}
	slog.Info("wa: business names looked up")
}

func (c *Client) syncContact(ctx context.Context, cli *whatsmeow.Client, jid types.JID) {
	ci, err := cli.Store.Contacts.GetContact(ctx, jid)
	if err != nil {
		slog.Warn("wa: reading contact", "err", err)
		return
	}
	c.upsertContact(ctx, toContact(pn(ctx, cli, jid, types.EmptyJID), ci))
}

// toContact keeps SavedName empty for people not in the admin's address book.
func toContact(jid types.JID, ci types.ContactInfo) model.Contact {
	saved := ci.FullName
	if saved == "" {
		saved = ci.FirstName
	}
	return model.Contact{JID: jid.String(), SavedName: saved, PushName: ci.PushName, BusinessName: ci.BusinessName}
}

func (c *Client) upsertContact(ctx context.Context, ct model.Contact) {
	if ct.SavedName == "" && ct.PushName == "" && ct.BusinessName == "" {
		return
	}
	if err := c.sink.UpsertContact(ctx, ct); err != nil {
		slog.Warn("wa: storing contact", "err", err)
	}
}

// chatReader is implemented by *store.Store. UpsertChat overwrites every flag, but group sync
// doesn't know muted/archived and history sync doesn't know created_by_me, so when the sink can
// read a chat we start from the stored row and change only what we know.
type chatReader interface {
	Chat(ctx context.Context, jid string) (model.Chat, bool, error)
}

func (c *Client) updateChat(ctx context.Context, jid string, f func(*model.Chat)) {
	c.chatMu.Lock()
	defer c.chatMu.Unlock()
	ch := model.Chat{JID: jid}
	if r, ok := c.sink.(chatReader); ok {
		if old, found, err := r.Chat(ctx, jid); err == nil && found {
			ch = old
		}
	}
	f(&ch)
	if err := c.sink.UpsertChat(ctx, ch); err != nil {
		slog.Warn("wa: storing chat", "err", err)
	}
}

// mutedNow interprets a MuteAction: end -1 (or 0) means muted until unmuted; otherwise the
// end time, in milliseconds (current clients) or seconds (older ones).
func mutedNow(muted bool, end int64, now time.Time) bool {
	if !muted {
		return false
	}
	if end <= 0 {
		return true
	}
	t := time.Unix(end, 0)
	if end > 1e12 {
		t = time.UnixMilli(end)
	}
	return t.After(now)
}
