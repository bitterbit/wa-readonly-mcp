package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/trust"
)

// Admin tier changes from the admin UI go through ApplyTiers, so each one can be undone exactly:
// every audit row carries the batch id and the chat's previous state ("prev").

// TierChange sets one chat's label. A nil Label means back to automatic (the label is removed).
type TierChange struct {
	JID   string
	Label *model.Label

	check bool         // UndoBatch: refuse unless the current label is still want
	want  *model.Label // nil = no label
}

// TierPrev is a chat's state before a change: its effective tier and its label (nil: none).
type TierPrev struct {
	Tier  model.Tier   `json:"tier"`
	Label *model.Label `json:"label"`
}

// TierAudit is the detail of an admin "label" or "label.clear" audit row. Label is nil for a clear.
// Agent "label" rows (SetLabel) have the label's fields only: no batch, no prev.
type TierAudit struct {
	*model.Label
	Batch string    `json:"batch,omitempty"`
	Prev  *TierPrev `json:"prev,omitempty"`
}

// ParseTierAudit reads a label or label.clear row's detail. A clear row's detail is the JID's
// batch and prev only, or empty for rows written before this existed.
func ParseTierAudit(detail json.RawMessage) (TierAudit, error) {
	var a TierAudit
	if len(detail) == 0 {
		return a, nil
	}
	err := json.Unmarshal(detail, &a) // allocates Label only if the row has label fields
	return a, err
}

// ErrChanged is UndoBatch's refusal: a chat in the batch changed after it, so nothing was undone.
var ErrChanged = errors.New("a chat in this change was changed again since; nothing was undone")

// ErrNoBatch means UndoBatch found no admin tier change with that batch id.
var ErrNoBatch = errors.New("no such change")

// ApplyTiers applies admin tier changes in one transaction and returns their batch id.
// Repeated JIDs keep their first change. Admin labels get SetAt now if it's zero.
func (s *Store) ApplyTiers(ctx context.Context, changes []TierChange) (string, error) {
	seen := map[string]bool{}
	var todo []TierChange
	for _, c := range changes {
		if c.JID != "" && !seen[c.JID] {
			seen[c.JID] = true
			todo = append(todo, c)
		}
	}
	if len(todo) == 0 {
		return "", errors.New("no chats to change")
	}
	// Automatic tiers, for prev: read before the transaction (the store has one connection).
	auto := make([]model.Tier, len(todo))
	for i, c := range todo {
		f, err := s.Facts(ctx, c.JID)
		if err != nil {
			return "", err
		}
		auto[i] = trust.DefaultTier(f)
	}
	b := make([]byte, 8)
	rand.Read(b)
	batch := hex.EncodeToString(b)
	now := time.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	for i, c := range todo {
		cur, err := labelTx(ctx, tx, c.JID)
		if err != nil {
			return "", err
		}
		if c.check && !sameLabel(cur, c.want) {
			return "", ErrChanged
		}
		prev := &TierPrev{Tier: auto[i], Label: cur}
		if cur != nil {
			prev.Tier = cur.Tier
		}
		e := model.AuditEntry{At: now, Actor: model.ActorAdmin, Target: c.JID}
		if c.Label == nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM labels WHERE jid = ?`, c.JID); err != nil {
				return "", err
			}
			e.Action, e.Detail = model.ActionLabelClear, mustJSON(TierAudit{Batch: batch, Prev: prev})
		} else {
			l := *c.Label
			l.JID = c.JID
			if l.SetAt.IsZero() {
				l.SetAt = now
			}
			l.SetAt = l.SetAt.UTC().Truncate(time.Second)
			if _, err := tx.ExecContext(ctx, `INSERT INTO labels(jid, tier, source, set_by, reason, set_at) VALUES(?, ?, ?, ?, ?, ?)
				ON CONFLICT(jid) DO UPDATE SET tier = excluded.tier, source = excluded.source, set_by = excluded.set_by,
				  reason = excluded.reason, set_at = excluded.set_at, expires_at = 0`,
				l.JID, l.Tier.String(), l.Source, l.SetBy, l.Reason, l.SetAt.Unix()); err != nil {
				return "", err
			}
			e.Action, e.Detail = model.ActionLabel, mustJSON(TierAudit{Label: &l, Batch: batch, Prev: prev})
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit(at, actor, action, target, detail) VALUES(?, ?, ?, ?, ?)`,
			e.At.Unix(), e.Actor, e.Action, e.Target, string(e.Detail)); err != nil {
			return "", err
		}
	}
	return batch, tx.Commit()
}

// UndoBatch restores every chat in a batch to its prev state, as a new batch (whose id it
// returns). It refuses with ErrChanged, changing nothing, if any of those chats changed since.
func (s *Store) UndoBatch(ctx context.Context, batch string) (string, error) {
	if batch == "" {
		return "", ErrNoBatch
	}
	rows, err := s.db.QueryContext(ctx, `SELECT action, target, detail FROM audit
		WHERE actor = ? AND action IN (?, ?) AND json_extract(detail, '$.batch') = ?
		ORDER BY id`, model.ActorAdmin, model.ActionLabel, model.ActionLabelClear, batch)
	if err != nil {
		return "", err
	}
	var changes []TierChange
	for rows.Next() {
		var action, target, detail string
		if err := rows.Scan(&action, &target, &detail); err != nil {
			rows.Close()
			return "", err
		}
		a, err := ParseTierAudit(json.RawMessage(detail))
		if err != nil || a.Prev == nil {
			rows.Close()
			return "", errors.Join(ErrNoBatch, err)
		}
		c := TierChange{JID: target, Label: a.Prev.Label, check: true}
		if action == model.ActionLabel {
			c.want = a.Label
		}
		changes = append(changes, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(changes) == 0 {
		return "", ErrNoBatch
	}
	return s.ApplyTiers(ctx, changes)
}

func labelTx(ctx context.Context, tx *sql.Tx, jid string) (*model.Label, error) {
	var l model.Label
	var tier string
	var at int64
	err := tx.QueryRowContext(ctx, `SELECT jid, tier, source, set_by, reason, set_at FROM labels
		WHERE jid = ? AND (expires_at = 0 OR expires_at > unixepoch())`, jid).
		Scan(&l.JID, &tier, &l.Source, &l.SetBy, &l.Reason, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if l.Tier, err = model.ParseTier(tier); err != nil {
		return nil, err
	}
	l.SetAt = fromUnix(at)
	return &l, nil
}

func sameLabel(a, b *model.Label) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Tier == b.Tier && a.Source == b.Source && a.SetBy == b.SetBy && a.Reason == b.Reason && a.SetAt.Unix() == b.SetAt.Unix()
}
