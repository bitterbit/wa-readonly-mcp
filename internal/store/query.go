package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// ---- chats and contacts ----

const chatCols = `jid, name, is_group, created_by_me, muted, archived, last_activity, read_until`

func scanChat(sc interface{ Scan(...any) error }) (model.Chat, error) {
	var c model.Chat
	var g, cbm, mu, ar int
	var la, ru int64
	err := sc.Scan(&c.JID, &c.Name, &g, &cbm, &mu, &ar, &la, &ru)
	c.IsGroup, c.CreatedByMe, c.Muted, c.Archived = g == 1, cbm == 1, mu == 1, ar == 1
	c.LastActivity, c.ReadUntil = fromUnix(la), fromUnix(ru)
	return c, err
}

// Chat returns one chat; ok is false if it doesn't exist.
func (s *Store) Chat(ctx context.Context, jid string) (c model.Chat, ok bool, err error) {
	c, err = scanChat(s.db.QueryRowContext(ctx, `SELECT `+chatCols+` FROM chats WHERE jid = ?`, jid))
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// Chats returns chats by most recent activity. Callers filter by trust and page with offset.
func (s *Store) Chats(ctx context.Context, limit, offset int) ([]model.Chat, error) {
	return s.chats(ctx, `SELECT `+chatCols+` FROM chats ORDER BY last_activity DESC, jid LIMIT ? OFFSET ?`, limit, offset)
}

func (s *Store) Contact(ctx context.Context, jid string) (c model.Contact, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT jid, saved_name, push_name, business_name FROM contacts WHERE jid = ?`, jid).
		Scan(&c.JID, &c.SavedName, &c.PushName, &c.BusinessName)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// SearchContacts matches query against names and the JID (phone number), case-insensitively.
func (s *Store) SearchContacts(ctx context.Context, query string, limit int) ([]model.Contact, error) {
	like := likeContains(query)
	rows, err := s.db.QueryContext(ctx, `SELECT jid, saved_name, push_name, business_name FROM contacts
		WHERE lower(saved_name) LIKE ? ESCAPE '\' OR lower(push_name) LIKE ? ESCAPE '\'
		OR lower(business_name) LIKE ? ESCAPE '\' OR jid LIKE ? ESCAPE '\'
		ORDER BY saved_name = '', saved_name, push_name LIMIT ?`, like, like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Contact
	for rows.Next() {
		var c model.Contact
		if err := rows.Scan(&c.JID, &c.SavedName, &c.PushName, &c.BusinessName); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SearchGroups matches query against group names, case-insensitively, most recently active first.
func (s *Store) SearchGroups(ctx context.Context, query string, limit int) ([]model.Chat, error) {
	return s.chats(ctx, `SELECT `+chatCols+` FROM chats WHERE is_group = 1 AND lower(name) LIKE ? ESCAPE '\'
		ORDER BY last_activity DESC, jid LIMIT ?`, likeContains(query), limit)
}

// likeContains is a LIKE pattern for "contains query", case-insensitive, with % and _ matched literally.
func likeContains(query string) string {
	q := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(query))
	return "%" + q + "%"
}

// GroupsOf returns the groups a person is a member of, most recently active first.
func (s *Store) GroupsOf(ctx context.Context, memberJID string, limit int) ([]model.Chat, error) {
	return s.chats(ctx, `SELECT `+chatCols+` FROM chats WHERE is_group = 1 AND jid IN
		(SELECT group_jid FROM group_members WHERE member_jid = ?) ORDER BY last_activity DESC, jid LIMIT ?`, memberJID, limit)
}

func (s *Store) chats(ctx context.Context, q string, args ...any) ([]model.Chat, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Chat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DisplayName is the best human name for a JID: saved name, business name, push name,
// chat name, then the phone number. It is raw, untrusted text: trust.Render decides whether to show it.
func (s *Store) DisplayName(ctx context.Context, jid string) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(
		(SELECT NULLIF(saved_name, '') FROM contacts WHERE jid = ?1),
		(SELECT NULLIF(business_name, '') FROM contacts WHERE jid = ?1),
		(SELECT NULLIF(push_name, '') FROM contacts WHERE jid = ?1),
		(SELECT NULLIF(name, '') FROM chats WHERE jid = ?1),
		'')`, jid).Scan(&name)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = userPart(jid)
	}
	return name, nil
}

const keyNamesLookedUp = "business_names_looked_up"

// NamelessChats lists the DMs, by phone JID, that have no name of any kind and at least one message
// from this account, without its chat with itself. After NamesLookedUp it lists none.
func (s *Store) NamelessChats(ctx context.Context, ownJID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.jid FROM chats c LEFT JOIN contacts ct ON ct.jid = c.jid
		WHERE c.jid LIKE '%@s.whatsapp.net' AND c.jid != ? AND c.name = ''
		AND COALESCE(ct.saved_name || ct.push_name || ct.business_name, '') = ''
		AND EXISTS(SELECT 1 FROM messages m WHERE m.chat_jid = c.jid AND m.from_me = 1)
		AND NOT EXISTS(SELECT 1 FROM kv WHERE key = ?)`, ownJID, keyNamesLookedUp)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		out = append(out, jid)
	}
	return out, rows.Err()
}

// NamesLookedUp records that the one business name lookup is done.
func (s *Store) NamesLookedUp(ctx context.Context) error { return s.SetKV(ctx, keyNamesLookedUp, "1") }

// ---- messages ----

const msgCols = `id, chat_jid, wa_id, sender_jid, from_me, ts, kind, text, media, reply_to_wa, mentions_me, edited_at, deleted_at`

func scanMsg(sc interface{ Scan(...any) error }) (model.Message, error) {
	var m model.Message
	var fromMe, mentions int
	var ts, edited, deleted int64
	var kind string
	var media sql.NullString
	err := sc.Scan(&m.ID, &m.ChatJID, &m.WAID, &m.SenderJID, &fromMe, &ts, &kind, &m.Text, &media, &m.ReplyToWA, &mentions, &edited, &deleted)
	if err != nil {
		return m, err
	}
	m.FromMe, m.MentionsMe, m.Kind = fromMe == 1, mentions == 1, model.Kind(kind)
	m.Time, m.EditedAt, m.DeletedAt = fromUnix(ts), fromUnix(edited), fromUnix(deleted)
	if media.Valid {
		m.Media = &model.MediaRef{}
		if err := json.Unmarshal([]byte(media.String), m.Media); err != nil {
			return m, err
		}
	}
	return m, nil
}

func (s *Store) Message(ctx context.Context, id int64) (m model.Message, ok bool, err error) {
	m, err = scanMsg(s.db.QueryRowContext(ctx, `SELECT `+msgCols+` FROM messages WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

func (s *Store) MessageByWA(ctx context.Context, chatJID, waID string) (m model.Message, ok bool, err error) {
	m, err = scanMsg(s.db.QueryRowContext(ctx, `SELECT `+msgCols+` FROM messages WHERE chat_jid = ? AND wa_id = ?`, chatJID, waID))
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

type MessagesQuery struct {
	Chat   string    // required
	Before time.Time // exclusive; zero = no bound
	After  time.Time // exclusive; zero = no bound
	Limit  int
}

// Messages returns messages in one chat, newest first.
func (s *Store) Messages(ctx context.Context, q MessagesQuery) ([]model.Message, error) {
	where, args := []string{"chat_jid = ?"}, []any{q.Chat}
	if !q.Before.IsZero() {
		where, args = append(where, "ts < ?"), append(args, q.Before.Unix())
	}
	if !q.After.IsZero() {
		where, args = append(where, "ts > ?"), append(args, q.After.Unix())
	}
	return s.messages(ctx, `SELECT `+msgCols+` FROM messages WHERE `+strings.Join(where, " AND ")+` ORDER BY ts DESC, id DESC LIMIT ?`, append(args, q.Limit)...)
}

// MessagesBetween returns messages from any chat with since <= time < until (zero = no bound)
// and id > afterID, in id order. Ids only grow, so afterID is a stable cursor even while old
// messages arrive from a history sync.
func (s *Store) MessagesBetween(ctx context.Context, since, until time.Time, afterID int64, limit int) ([]model.Message, error) {
	where, args := []string{"id > ?"}, []any{afterID}
	if !since.IsZero() {
		where, args = append(where, "ts >= ?"), append(args, since.Unix())
	}
	if !until.IsZero() {
		where, args = append(where, "ts < ?"), append(args, until.Unix())
	}
	return s.messages(ctx, `SELECT `+msgCols+` FROM messages WHERE `+strings.Join(where, " AND ")+` ORDER BY id LIMIT ?`, append(args, limit)...)
}

type SearchQuery struct {
	Query  string // FTS5 query; plain words are ANDed
	Chat   string // optional
	Sender string // optional
	Since  time.Time
	Limit  int
}

// Search runs a full-text search, best match first. Deleted messages never match (their text is blank).
func (s *Store) Search(ctx context.Context, q SearchQuery) ([]model.Message, error) {
	fts := ftsQuery(q.Query)
	if fts == "" {
		return nil, nil // a blank query matches nothing (FTS5 would reject it)
	}
	where, args := []string{"messages_fts MATCH ?"}, []any{fts}
	if q.Chat != "" {
		where, args = append(where, "m.chat_jid = ?"), append(args, q.Chat)
	}
	if q.Sender != "" {
		where, args = append(where, "m.sender_jid = ?"), append(args, q.Sender)
	}
	if !q.Since.IsZero() {
		where, args = append(where, "m.ts >= ?"), append(args, q.Since.Unix())
	}
	cols := "m." + strings.ReplaceAll(msgCols, ", ", ", m.")
	return s.messages(ctx, `SELECT `+cols+` FROM messages_fts JOIN messages m ON m.id = messages_fts.rowid
		WHERE `+strings.Join(where, " AND ")+` ORDER BY rank LIMIT ?`, append(args, q.Limit)...)
}

// ftsQuery quotes each word so user input can't use FTS5 syntax (and can't error on stray quotes).
func ftsQuery(q string) string {
	var parts []string
	for _, w := range strings.Fields(q) {
		parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " ")
}

func (s *Store) messages(ctx context.Context, q string, args ...any) ([]model.Message, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Message
	for rows.Next() {
		m, err := scanMsg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- outbox ----

// EventsAfter returns outbox events with seq > after, oldest first.
func (s *Store) EventsAfter(ctx context.Context, after int64, limit int) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, kind, chat_jid, message_id, at FROM events WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Event
	for rows.Next() {
		var e model.Event
		var kind string
		var at int64
		if err := rows.Scan(&e.Seq, &kind, &e.ChatJID, &e.MessageID, &at); err != nil {
			return nil, err
		}
		e.Kind, e.At = model.EventKind(kind), fromUnix(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// LatestSeq is the newest outbox seq (0 if empty).
func (s *Store) LatestSeq(ctx context.Context) (int64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&v)
	return v, err
}

// ---- trust data ----

// Facts gathers what trust needs about a chat or person. Works for unknown JIDs (zero facts).
func (s *Store) Facts(ctx context.Context, jid string) (model.Facts, error) {
	f := model.Facts{JID: jid, IsGroup: isGroupJID(jid)}
	admin, err := s.Admin(ctx)
	if err != nil {
		return f, err
	}
	f.AdminPhone = phoneOf(admin)
	var cbm, mu, ar int
	var firstSeen int64
	err = s.db.QueryRowContext(ctx, `SELECT created_by_me, muted, archived, first_seen FROM chats WHERE jid = ?`, jid).Scan(&cbm, &mu, &ar, &firstSeen)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return f, err
	}
	f.CreatedByMe, f.Muted, f.Archived, f.FirstSeen = cbm == 1, mu == 1, ar == 1, fromUnix(firstSeen)
	var replied int
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE chat_jid = ? AND from_me = 1)`, jid).Scan(&replied); err != nil {
		return f, err
	}
	f.Replied = replied == 1
	if f.IsGroup {
		return f, nil
	}
	f.Phone = phoneOf(jid)
	var cFirst int64
	err = s.db.QueryRowContext(ctx, `SELECT saved_name, push_name, first_seen FROM contacts WHERE jid = ?`, jid).Scan(&f.SavedName, &f.PushName, &cFirst)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return f, err
	}
	f.Saved = f.SavedName != ""
	if cFirst != 0 && (f.FirstSeen.IsZero() || cFirst < firstSeen) {
		f.FirstSeen = fromUnix(cFirst)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_members WHERE member_jid = ?`, jid).Scan(&f.CommonGroups); err != nil {
		return f, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT text FROM messages WHERE sender_jid = ? AND from_me = 0 ORDER BY ts, id LIMIT 1`, jid).Scan(&f.FirstMessageText)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return f, err
	}
	return f, nil
}

// Label returns the explicit label for a JID, or nil if it has the default tier.
func (s *Store) Label(ctx context.Context, jid string) (*model.Label, error) {
	var l model.Label
	var tier string
	var at int64
	var exp int64
	err := s.db.QueryRowContext(ctx, `SELECT jid, tier, source, set_by, reason, set_at, expires_at FROM labels
		WHERE jid = ? AND (expires_at = 0 OR expires_at > unixepoch())`, jid).
		Scan(&l.JID, &tier, &l.Source, &l.SetBy, &l.Reason, &at, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if l.Tier, err = model.ParseTier(tier); err != nil {
		return nil, err
	}
	l.SetAt, l.ExpiresAt = fromUnix(at), fromUnix(exp)
	return &l, nil
}

// Labels lists every explicit label, newest first.
func (s *Store) Labels(ctx context.Context) ([]model.Label, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT jid, tier, source, set_by, reason, set_at FROM labels
		WHERE expires_at = 0 OR expires_at > unixepoch() ORDER BY set_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Label
	for rows.Next() {
		var l model.Label
		var tier string
		var at int64
		if err := rows.Scan(&l.JID, &tier, &l.Source, &l.SetBy, &l.Reason, &at); err != nil {
			return nil, err
		}
		l.Tier, _ = model.ParseTier(tier)
		l.SetAt = fromUnix(at)
		out = append(out, l)
	}
	return out, rows.Err()
}

// SetLabel writes a label and its audit entry. It does no policy checks:
// callers (trust.CanDemote for agents, the admin UI for the admin) decide what is allowed.
func (s *Store) SetLabel(ctx context.Context, l model.Label) error {
	if l.SetAt.IsZero() {
		l.SetAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO labels(jid, tier, source, set_by, reason, set_at, expires_at) VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET tier = excluded.tier, source = excluded.source, set_by = excluded.set_by,
		  reason = excluded.reason, set_at = excluded.set_at, expires_at = excluded.expires_at`,
		l.JID, l.Tier.String(), l.Source, l.SetBy, l.Reason, l.SetAt.Unix(), unix(l.ExpiresAt))
	if err != nil {
		return err
	}
	return s.Audit(ctx, model.AuditEntry{Actor: l.SetBy, Action: model.ActionLabel, Target: l.JID, Detail: mustJSON(l)})
}

// SetTemporaryLabel writes a label with an end time (l.ExpiresAt) unless the JID has a label
// without one, which it leaves alone. It audits only a write. No policy checks; the caller decides.
func (s *Store) SetTemporaryLabel(ctx context.Context, l model.Label) error {
	if l.SetAt.IsZero() {
		l.SetAt = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO labels(jid, tier, source, set_by, reason, set_at, expires_at) VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET tier = excluded.tier, source = excluded.source, set_by = excluded.set_by,
		  reason = excluded.reason, set_at = excluded.set_at, expires_at = excluded.expires_at
		WHERE labels.expires_at != 0`,
		l.JID, l.Tier.String(), l.Source, l.SetBy, l.Reason, l.SetAt.Unix(), unix(l.ExpiresAt))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	return s.Audit(ctx, model.AuditEntry{Actor: l.SetBy, Action: model.ActionLabel, Target: l.JID, Detail: mustJSON(l)})
}

// ClearLabel returns a JID to its default tier (admin only).
func (s *Store) ClearLabel(ctx context.Context, jid, by string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM labels WHERE jid = ?`, jid); err != nil {
		return err
	}
	return s.Audit(ctx, model.AuditEntry{Actor: by, Action: model.ActionLabelClear, Target: jid})
}

func (s *Store) AddNote(ctx context.Context, n model.Note) error {
	if n.At.IsZero() {
		n.At = time.Now()
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO notes(jid, text, by, at) VALUES(?, ?, ?, ?)`, n.JID, n.Text, n.By, n.At.Unix()); err != nil {
		return err
	}
	return s.Audit(ctx, model.AuditEntry{Actor: n.By, Action: model.ActionNote, Target: n.JID, Detail: mustJSON(n)})
}

func (s *Store) Notes(ctx context.Context, jid string) ([]model.Note, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, jid, text, by, at FROM notes WHERE jid = ? ORDER BY at`, jid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Note
	for rows.Next() {
		var n model.Note
		var at int64
		if err := rows.Scan(&n.ID, &n.JID, &n.Text, &n.By, &at); err != nil {
			return nil, err
		}
		n.At = fromUnix(at)
		out = append(out, n)
	}
	return out, rows.Err()
}

// ---- audit ----

func (s *Store) Audit(ctx context.Context, e model.AuditEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit(at, actor, action, target, detail) VALUES(?, ?, ?, ?, ?)`,
		e.At.Unix(), e.Actor, e.Action, e.Target, string(e.Detail))
	return err
}

// AuditLog returns entries newest first, with id < before (0 = from the newest).
// With actions, only entries with one of those actions are returned.
func (s *Store) AuditLog(ctx context.Context, before int64, limit int, actions ...string) ([]model.AuditEntry, error) {
	if before == 0 {
		before = 1 << 62
	}
	where, args := "id < ?", []any{before}
	if len(actions) > 0 {
		in, a := inList(actions)
		where, args = where+" AND action IN ("+in+")", append(args, a...)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, actor, action, target, detail FROM audit WHERE `+where+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.AuditEntry
	for rows.Next() {
		var e model.AuditEntry
		var at int64
		var detail string
		if err := rows.Scan(&e.ID, &at, &e.Actor, &e.Action, &e.Target, &detail); err != nil {
			return nil, err
		}
		e.At = fromUnix(at)
		if detail != "" {
			e.Detail = json.RawMessage(detail)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// userPart returns "15551234567" for "15551234567@s.whatsapp.net" (or "15551234567:12@...").
func userPart(jid string) string {
	u, _, _ := strings.Cut(jid, "@")
	u, _, _ = strings.Cut(u, ":")
	return u
}

// phoneOf returns the phone digits of a person JID, or "" for groups and @lid.
func phoneOf(jid string) string {
	if !strings.HasSuffix(jid, "@s.whatsapp.net") {
		return ""
	}
	return userPart(jid)
}
