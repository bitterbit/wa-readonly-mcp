package wa

import (
	"fmt"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// op is what a WhatsApp message turns into on the sink.
type op int

const (
	opSkip op = iota
	opAdd
	opEdit   // EditMessage(ChatJID, WAID, Text, Time)
	opDelete // DeleteMessage(ChatJID, WAID, Time)
)

// toModel maps a message event to a sink operation. It is pure: it doesn't touch the network
// or any store. JIDs are taken as given (the caller normalizes @lid and sets the owner as sender
// of FromMe messages); isMe reports whether a JID string is the owner.
func toModel(e *events.Message, isMe func(string) bool) (op, model.Message) {
	info := e.Info
	if info.Chat == types.StatusBroadcastJID || info.Chat.Server == types.NewsletterServer || e.Message == nil {
		return opSkip, model.Message{}
	}
	m := model.Message{
		WAID:      info.ID,
		ChatJID:   info.Chat.ToNonAD().String(),
		SenderJID: info.Sender.ToNonAD().String(),
		FromMe:    info.IsFromMe,
		Time:      info.Timestamp,
	}
	msg := e.Message

	if pm := msg.GetProtocolMessage(); pm != nil {
		switch pm.GetType() {
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			m.WAID = pm.GetKey().GetID()
			_, m.Text, _, _ = content(pm.GetEditedMessage())
			return opEdit, m
		case waE2E.ProtocolMessage_REVOKE:
			m.WAID = pm.GetKey().GetID()
			return opDelete, m
		default:
			return opSkip, model.Message{}
		}
	}

	kind, text, media, ci := content(msg)
	if kind == "" {
		return opSkip, model.Message{} // reactions, poll votes, key distribution, unknown
	}
	if e.IsEdit { // an edit without a protocol wrapper: the event's own ID is the edited message
		m.Text = text
		return opEdit, m
	}
	m.Kind, m.Text, m.Media = kind, text, media
	m.ReplyToWA = ci.GetStanzaID()
	if !m.FromMe {
		if p := ci.GetParticipant(); m.ReplyToWA != "" && p != "" && isMe(p) {
			m.MentionsMe = true
		}
		for _, j := range ci.GetMentionedJID() {
			if isMe(j) {
				m.MentionsMe = true
			}
		}
	}
	return opAdd, m
}

// content extracts kind, text (body, caption or a short description), media and context info.
// An empty kind means the message has nothing we keep.
func content(msg *waE2E.Message) (model.Kind, string, *model.MediaRef, *waE2E.ContextInfo) {
	if msg == nil {
		return "", "", nil, nil
	}
	switch {
	case msg.GetConversation() != "":
		return model.KindText, msg.GetConversation(), nil, nil
	case msg.GetExtendedTextMessage() != nil:
		t := msg.GetExtendedTextMessage()
		return model.KindText, t.GetText(), nil, t.GetContextInfo()
	case msg.GetImageMessage() != nil:
		i := msg.GetImageMessage()
		return model.KindImage, i.GetCaption(), &model.MediaRef{
			Mime: i.GetMimetype(), Size: int64(i.GetFileLength()), DirectPath: i.GetDirectPath(),
			MediaKey: i.GetMediaKey(), FileSHA256: i.GetFileSHA256(), FileEncSHA256: i.GetFileEncSHA256(),
		}, i.GetContextInfo()
	case msg.GetVideoMessage() != nil || msg.GetPtvMessage() != nil:
		v := msg.GetVideoMessage()
		if v == nil {
			v = msg.GetPtvMessage()
		}
		return model.KindVideo, v.GetCaption(), &model.MediaRef{
			Mime: v.GetMimetype(), Size: int64(v.GetFileLength()), Seconds: int(v.GetSeconds()), DirectPath: v.GetDirectPath(),
			MediaKey: v.GetMediaKey(), FileSHA256: v.GetFileSHA256(), FileEncSHA256: v.GetFileEncSHA256(),
		}, v.GetContextInfo()
	case msg.GetAudioMessage() != nil:
		a := msg.GetAudioMessage()
		return model.KindAudio, "", &model.MediaRef{
			Mime: a.GetMimetype(), Size: int64(a.GetFileLength()), Seconds: int(a.GetSeconds()), Voice: a.GetPTT(),
			DirectPath: a.GetDirectPath(), MediaKey: a.GetMediaKey(), FileSHA256: a.GetFileSHA256(), FileEncSHA256: a.GetFileEncSHA256(),
		}, a.GetContextInfo()
	case msg.GetDocumentMessage() != nil:
		d := msg.GetDocumentMessage()
		return model.KindDocument, d.GetCaption(), &model.MediaRef{
			Mime: d.GetMimetype(), FileName: d.GetFileName(), Size: int64(d.GetFileLength()), DirectPath: d.GetDirectPath(),
			MediaKey: d.GetMediaKey(), FileSHA256: d.GetFileSHA256(), FileEncSHA256: d.GetFileEncSHA256(),
		}, d.GetContextInfo()
	case msg.GetStickerMessage() != nil:
		s := msg.GetStickerMessage()
		return model.KindSticker, "", &model.MediaRef{
			Mime: s.GetMimetype(), Size: int64(s.GetFileLength()), DirectPath: s.GetDirectPath(),
			MediaKey: s.GetMediaKey(), FileSHA256: s.GetFileSHA256(), FileEncSHA256: s.GetFileEncSHA256(),
		}, s.GetContextInfo()
	}
	if p := poll(msg); p != nil {
		return model.KindOther, "poll: " + p.GetName(), nil, p.GetContextInfo()
	}
	switch {
	case msg.GetLocationMessage() != nil:
		l := msg.GetLocationMessage()
		return model.KindOther, describe("location", l.GetName(), l.GetAddress()), nil, l.GetContextInfo()
	case msg.GetLiveLocationMessage() != nil:
		return model.KindOther, "live location", nil, msg.GetLiveLocationMessage().GetContextInfo()
	case msg.GetContactMessage() != nil:
		c := msg.GetContactMessage()
		return model.KindOther, describe("contact card", c.GetDisplayName()), nil, c.GetContextInfo()
	case msg.GetContactsArrayMessage() != nil:
		c := msg.GetContactsArrayMessage()
		return model.KindOther, fmt.Sprintf("%d contact cards", len(c.GetContacts())), nil, c.GetContextInfo()
	case msg.GetEventMessage() != nil:
		ev := msg.GetEventMessage()
		return model.KindOther, describe("event", ev.GetName()), nil, ev.GetContextInfo()
	case msg.GetGroupInviteMessage() != nil:
		g := msg.GetGroupInviteMessage()
		return model.KindOther, describe("group invite", g.GetGroupName()), nil, g.GetContextInfo()
	}
	return "", "", nil, nil
}

func poll(msg *waE2E.Message) *waE2E.PollCreationMessage {
	for _, p := range []*waE2E.PollCreationMessage{msg.GetPollCreationMessage(), msg.GetPollCreationMessageV2(),
		msg.GetPollCreationMessageV3(), msg.GetPollCreationMessageV5(), msg.GetPollCreationMessageV6()} {
		if p != nil {
			return p
		}
	}
	return nil
}

// describe joins a label with the non-empty details: "location: Cafe, 1 Main St".
func describe(label string, details ...string) string {
	s := label
	sep := ": "
	for _, d := range details {
		if d != "" {
			s += sep + d
			sep = ", "
		}
	}
	return s
}

// ownerMatcher reports whether a JID string is the owner, by phone number or LID.
func ownerMatcher(pn, lid types.JID) func(string) bool {
	return func(s string) bool {
		j, err := types.ParseJID(s)
		if err != nil || j.User == "" {
			return false
		}
		return (j.Server == types.DefaultUserServer && j.User == pn.User) ||
			(j.Server == types.HiddenUserServer && j.User == lid.User)
	}
}
