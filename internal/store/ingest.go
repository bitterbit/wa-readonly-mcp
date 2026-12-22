package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

var _ model.Sink = (*Store)(nil)

func (s *Store) SetAdmin(ctx context.Context, adminJID string) error {
	return s.SetKV(ctx, keyAdminJID, adminJID)
}

// UpsertChat creates or updates a chat. Empty Name keeps the stored name.
func (s *Store) UpsertChat(ctx context.Context, c model.Chat) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO chats(jid, name, is_group, created_by_me, muted, archived, first_seen)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET
		  name = CASE WHEN excluded.name != '' THEN excluded.name ELSE chats.name END,
		  is_group = excluded.is_group, created_by_me = excluded.created_by_me,
		  muted = excluded.muted, archived = excluded.archived`,
		c.JID, c.Name, b2i(c.IsGroup), b2i(c.CreatedByMe), b2i(c.Muted), b2i(c.Archived), time.Now().Unix())
	return err
}

// UpsertContact creates or updates a contact. Empty name fields keep the stored values.
func (s *Store) UpsertContact(ctx context.Context, c model.Contact) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO contacts(jid, saved_name, push_name, business_name, first_seen)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET
		  saved_name = CASE WHEN excluded.saved_name != '' THEN excluded.saved_name ELSE contacts.saved_name END,
		  push_name = CASE WHEN excluded.push_name != '' THEN excluded.push_name ELSE contacts.push_name END,
		  business_name = CASE WHEN excluded.business_name != '' THEN excluded.business_name ELSE contacts.business_name END`,
		c.JID, c.SavedName, c.PushName, c.BusinessName, time.Now().Unix())
	return err
}

func (s *Store) SetGroupMembers(ctx context.Context, groupJID string, members []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_jid = ?`, groupJID); err != nil {
		return err
	}
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO group_members(group_jid, member_jid) VALUES(?, ?)`, groupJID, m); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AddMessage stores a message and, unless it's from history sync, appends an outbox event, atomically.
// The chat row is created if missing. A duplicate (chat, wa_id) is ignored.
func (s *Store) AddMessage(ctx context.Context, m model.Message) error {
	var media any
	if m.Media != nil {
		b, err := json.Marshal(m.Media)
		if err != nil {
			return err
		}
		media = string(b)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := m.Time.Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO chats(jid, is_group, first_seen) VALUES(?, ?, ?) ON CONFLICT(jid) DO NOTHING`,
		m.ChatJID, b2i(isGroupJID(m.ChatJID)), ts); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO messages(chat_jid, wa_id, sender_jid, from_me, ts, kind, text, media, reply_to_wa, mentions_me)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(chat_jid, wa_id) DO NOTHING`,
		m.ChatJID, m.WAID, m.SenderJID, b2i(m.FromMe), ts, string(m.Kind), m.Text, media, m.ReplyToWA, b2i(m.MentionsMe))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // duplicate
	}
	id, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `UPDATE chats SET last_activity = MAX(last_activity, ?), first_seen = MIN(first_seen, ?) WHERE jid = ?`,
		ts, ts, m.ChatJID); err != nil {
		return err
	}
	if !m.FromMe && m.SenderJID != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO contacts(jid, first_seen) VALUES(?, ?) ON CONFLICT(jid) DO UPDATE SET first_seen = MIN(first_seen, excluded.first_seen)`,
			m.SenderJID, ts); err != nil {
			return err
		}
	}
	if err := applyPendingPromotion(ctx, tx, m.ChatJID, ts); err != nil {
		return err
	}
	if !m.History {
		if err := addEvent(ctx, tx, model.EventMessage, m.ChatJID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EditMessage overwrites the text. Unknown, deleted or unchanged messages are ignored (no event).
func (s *Store) EditMessage(ctx context.Context, chatJID, waID, newText string, at time.Time) error {
	return s.change(ctx, model.EventEdit, chatJID, waID,
		`UPDATE messages SET text = ?, edited_at = ? WHERE chat_jid = ? AND wa_id = ? AND deleted_at = 0 AND text != ?`,
		newText, at.Unix(), chatJID, waID, newText)
}

// DeleteMessage blanks text and media and leaves a tombstone. Unknown or already-deleted messages are ignored.
func (s *Store) DeleteMessage(ctx context.Context, chatJID, waID string, at time.Time) error {
	return s.change(ctx, model.EventDelete, chatJID, waID,
		`UPDATE messages SET text = '', media = NULL, deleted_at = ? WHERE chat_jid = ? AND wa_id = ? AND deleted_at = 0`,
		at.Unix(), chatJID, waID)
}

func (s *Store) change(ctx context.Context, kind model.EventKind, chatJID, waID, q string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM messages WHERE chat_jid = ? AND wa_id = ?`, chatJID, waID).Scan(&id); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, kind, chatJID, id); err != nil {
		return err
	}
	return tx.Commit()
}

func addEvent(ctx context.Context, tx *sql.Tx, kind model.EventKind, chatJID string, msgID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO events(kind, chat_jid, message_id, at) VALUES(?, ?, ?, ?)`,
		string(kind), chatJID, msgID, time.Now().Unix())
	return err
}

func isGroupJID(jid string) bool {
	return len(jid) > 5 && jid[len(jid)-5:] == "@g.us"
}

// AddPendingPromotion saves an agent's promotion of a number that hasn't written yet (l.Tier,
// l.SetBy, l.Reason), to apply to its chat's first message before until. It replaces an earlier
// one for that JID and drops expired ones.
func (s *Store) AddPendingPromotion(ctx context.Context, l model.Label, until time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pending_promotions WHERE until <= ?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO pending_promotions(jid, tier, set_by, reason, until) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(jid) DO UPDATE SET tier = excluded.tier, set_by = excluded.set_by, reason = excluded.reason, until = excluded.until`,
		l.JID, l.Tier.String(), l.SetBy, l.Reason, until.Unix())
	return err
}

// applyPendingPromotion turns a chat's pending promotion into an agent label when a message at ts
// arrives before it expires, in the message's transaction so the message is shown at that tier.
// A label set since (by the admin or an agent) wins.
func applyPendingPromotion(ctx context.Context, tx *sql.Tx, chatJID string, ts int64) error {
	var l model.Label
	var tier string
	err := tx.QueryRowContext(ctx, `DELETE FROM pending_promotions WHERE jid = ? AND until > ? RETURNING tier, set_by, reason`,
		chatJID, ts).Scan(&tier, &l.SetBy, &l.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if l.Tier, err = model.ParseTier(tier); err != nil {
		return err
	}
	l.JID, l.Source, l.SetAt = chatJID, model.SourceAgent, time.Now().UTC().Truncate(time.Second)
	res, err := tx.ExecContext(ctx, `INSERT INTO labels(jid, tier, source, set_by, reason, set_at) VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(jid) DO NOTHING`, l.JID, tier, l.Source, l.SetBy, l.Reason, l.SetAt.Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit(at, actor, action, target, detail) VALUES(?, ?, ?, ?, ?)`,
		l.SetAt.Unix(), l.SetBy, model.ActionLabel, l.JID, string(mustJSON(l)))
	return err
}
