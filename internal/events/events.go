// Package events turns the outbox into webhook pings: the batcher (tier rules, debounce,
// digest) and the sender (HMAC signature, retries with backoff for 24 h). It owns the
// webhook_* tables in app.db, so nothing is lost across restarts.
//
// CONTRACT: New, Run, TestPing and Health are fixed by the lead.
//
// # Deliveries
//
// Each delivery is a POST with a JSON body:
//
//	{"type":"immediate|batched|digest|test","agent":"<name>","sent_at":"<RFC3339>",
//	 "messages":[...],"latest_seq":"<n>"}
//
// messages are rendered exactly as get_updates renders them for that agent. Two headers
// sign it: X-Timestamp (unix seconds) and X-Signature: sha256=<hex HMAC-SHA256(secret,
// timestamp + "." + body)>.
//
// # Verifying a delivery (receiver side)
//
// Recompute the HMAC over the raw body, compare in constant time, and reject old timestamps
// so a captured delivery can't be replayed:
//
//	ts := r.Header.Get("X-Timestamp")
//	mac := hmac.New(sha256.New, []byte(secret))
//	mac.Write([]byte(ts + "."))
//	mac.Write(body) // the raw request body, before any JSON decoding
//	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
//	sec, _ := strconv.ParseInt(ts, 10, 64)
//	ok := hmac.Equal([]byte(want), []byte(r.Header.Get("X-Signature"))) &&
//		time.Since(time.Unix(sec, 0)).Abs() < 5*time.Minute
//
// The same check in a shell, with the body saved to body.json:
//
//	want="sha256=$( { printf '%s.' "$TS"; cat body.json; } | openssl dgst -sha256 -hmac "$SECRET" -r | cut -d' ' -f1)"
//	[ "$want" = "$SIGNATURE" ] && echo valid
package events

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/mcp"
	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/trust"
)

// Batch statuses in webhook_batches.status.
const (
	statusPending = "pending"
	statusSent    = "sent"
	statusDropped = "dropped"
)

// Ping classes, most urgent first. A delivery's type is its most urgent class.
const (
	immediate = "immediate"
	batched   = "batched"
	digest    = "digest"
)

var rank = map[string]int{immediate: 3, batched: 2, digest: 1}

// backlog is how far back the batcher looks when an agent first gets a webhook (same as get_updates).
const backlog = 24 * time.Hour

// Timing holds every delay the service uses. Only tests and smoke change it.
type Timing struct {
	Tick       time.Duration // how often Run looks for new events and due deliveries
	Quiet      time.Duration // immediate: send once the chat has been quiet this long,
	MaxWait    time.Duration // or this long after its first waiting event
	Batch      time.Duration // batched: send this long after the first waiting event
	Digest     time.Duration // digest: send this long after the first waiting event
	FirstRetry time.Duration // backoff doubles from here,
	MaxRetry   time.Duration // up to here,
	GiveUp     time.Duration // and the batch is dropped once it is this old
}

var DefaultTiming = Timing{
	Tick: 3 * time.Second, Quiet: 30 * time.Second, MaxWait: time.Minute, Batch: 5 * time.Minute,
	Digest: time.Hour, FirstRetry: 30 * time.Second, MaxRetry: time.Hour, GiveUp: 24 * time.Hour,
}

// Faster divides every delay by n (serve -ping-speedup, for smoke).
func (t Timing) Faster(n int) Timing {
	if n <= 1 {
		return t
	}
	d := time.Duration(n)
	return Timing{t.Tick / d, t.Quiet / d, t.MaxWait / d, t.Batch / d, t.Digest / d, t.FirstRetry / d, t.MaxRetry / d, t.GiveUp / d}
}

type Service struct {
	deps   mcp.Deps
	now    func() time.Time
	client *http.Client
	Timing Timing // set before Run; defaults to DefaultTiming
}

// New creates the service. now is injectable for tests (fake clock).
func New(deps mcp.Deps, now func() time.Time, client *http.Client) *Service {
	if now == nil {
		now = time.Now
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Service{deps: deps, now: now, client: client, Timing: DefaultTiming}
}

// Run batches and delivers until ctx is done.
func (s *Service) Run(ctx context.Context) error {
	t := time.NewTicker(s.Timing.Tick)
	defer t.Stop()
	for {
		if err := s.tick(ctx); err != nil && ctx.Err() == nil {
			slog.Error("webhooks", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// delivery is the JSON body of every POST.
type delivery struct {
	Type      string                  `json:"type"`
	Agent     string                  `json:"agent"`
	SentAt    time.Time               `json:"sent_at"`
	Messages  []model.RenderedMessage `json:"messages"`
	LatestSeq string                  `json:"latest_seq"`
}

// TestPing sends a signed test delivery to one agent's webhook now (admin UI button).
func (s *Service) TestPing(ctx context.Context, agentID int64) error {
	a, ok, err := s.deps.Store.Agent(ctx, agentID)
	if err != nil {
		return err
	}
	if !ok || !hasWebhook(a) {
		return errors.New("agent not found, revoked, or without a webhook URL and secret")
	}
	seq, err := s.deps.Store.LatestSeq(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(delivery{Type: "test", Agent: a.Name, SentAt: s.now().UTC(),
		Messages: []model.RenderedMessage{}, LatestSeq: strconv.FormatInt(seq, 10)})
	if err != nil {
		return err
	}
	return s.post(ctx, a, body)
}

// Health is shown on the admin UI's health page.
type Health struct {
	Pending  int       `json:"pending"` // batches waiting to be sent or retried
	Dropped  int       `json:"dropped"` // batches given up on after 24 h of retries
	LastSent time.Time `json:"last_sent,omitzero"`
}

// Health reports webhook delivery state.
func (s *Service) Health(ctx context.Context) (Health, error) {
	var h Health
	var last int64
	err := s.db().QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE status = ?),
		COUNT(*) FILTER (WHERE status = ?),
		COALESCE(MAX(sent_at), 0)
		FROM webhook_batches`, statusPending, statusDropped).Scan(&h.Pending, &h.Dropped, &last)
	if last != 0 {
		h.LastSent = time.Unix(last, 0).UTC()
	}
	return h, err
}

// Sign returns the hex HMAC-SHA256 of timestamp + "." + body (X-Signature without "sha256=").
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) db() *sql.DB { return s.deps.Store.DB() }

func hasWebhook(a model.Agent) bool {
	return a.RevokedAt.IsZero() && a.WebhookURL != "" && a.WebhookSecret != ""
}

// tick is one pass of Run: classify new events, cut due batches, send due batches.
// The store has one connection, so rows are always read fully before the next query.
func (s *Service) tick(ctx context.Context) error {
	agents, err := s.deps.Store.Agents(ctx)
	if err != nil {
		return err
	}
	for _, a := range agents {
		if !hasWebhook(a) {
			continue
		}
		if err := s.collect(ctx, a); err != nil {
			return fmt.Errorf("agent %s: %w", a.Name, err)
		}
		if err := s.cut(ctx, a); err != nil {
			return fmt.Errorf("agent %s: %w", a.Name, err)
		}
	}
	return s.deliver(ctx)
}

// collect classifies the outbox events after the agent's cursor and records those that ping.
func (s *Service) collect(ctx context.Context, a model.Agent) error {
	now := s.now()
	var cursor int64
	err := s.db().QueryRowContext(ctx, `SELECT seq FROM webhook_cursors WHERE agent_id = ?`, a.ID).Scan(&cursor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	r := trust.Resolver{L: s.deps.Store}
	for {
		evs, err := s.deps.Store.EventsAfter(ctx, cursor, 500)
		if err != nil || len(evs) == 0 {
			return err
		}
		for _, e := range evs {
			class, err := s.classify(ctx, r, a, e, now)
			if err != nil {
				return err
			}
			if class != "" {
				// INSERT OR IGNORE: a crash before the cursor moves just reclassifies.
				if _, err := s.db().ExecContext(ctx, `INSERT OR IGNORE INTO webhook_events(agent_id, seq, message_id, chat_jid, class, seen_at)
					VALUES(?, ?, ?, ?, ?, ?)`, a.ID, e.Seq, e.MessageID, e.ChatJID, class, now.Unix()); err != nil {
					return err
				}
			}
			cursor = e.Seq
		}
		if _, err := s.db().ExecContext(ctx, `INSERT INTO webhook_cursors(agent_id, seq) VALUES(?, ?)
			ON CONFLICT(agent_id) DO UPDATE SET seq = excluded.seq`, a.ID, cursor); err != nil {
			return err
		}
	}
}

// classify returns the ping class of one event for one agent, or "" if it never pings
// (PLAN.md "Pings"): not a new message, from the admin, too old, invisible, or spam.
func (s *Service) classify(ctx context.Context, r trust.Resolver, a model.Agent, e model.Event, now time.Time) (string, error) {
	if e.Kind != model.EventMessage || e.At.Before(now.Add(-backlog)) {
		return "", nil
	}
	m, ok, err := s.deps.Store.Message(ctx, e.MessageID)
	if err != nil || !ok || m.FromMe {
		return "", err
	}
	chatTier, err := r.Tier(ctx, m.ChatJID)
	if err != nil || chatTier < model.TierUnknown || !trust.Visible(a, m.ChatJID, chatTier) {
		return "", err
	}
	msgTier, err := r.MessageTier(ctx, m.ChatJID, m.SenderJID)
	if err != nil || msgTier < model.TierUnknown || !trust.Visible(a, m.ChatJID, msgTier) {
		return "", err
	}
	chat, _, err := s.deps.Store.Chat(ctx, m.ChatJID)
	if err != nil {
		return "", err
	}
	isGroup := chat.IsGroup || strings.HasSuffix(m.ChatJID, "@g.us")
	var class string
	switch {
	case chatTier == model.TierPriority:
		class = immediate
	case chatTier == model.TierKnown && !isGroup, m.MentionsMe:
		class = batched
	default:
		class = digest
	}
	if chat.Muted || chat.Archived {
		class = map[string]string{immediate: batched, batched: digest, digest: digest}[class]
	}
	return class, nil
}

type waiting struct {
	seq, msgID int64
	chat       string
	class      string
	seen       time.Time
}

// cut turns the agent's due waiting events into one batch: immediate per chat (quiet or
// max wait), batched and digest per agent (time since the first waiting event of that class).
func (s *Service) cut(ctx context.Context, a model.Agent) error {
	rows, err := s.db().QueryContext(ctx, `SELECT seq, message_id, chat_jid, class, seen_at FROM webhook_events
		WHERE agent_id = ? AND batch_id = 0 ORDER BY seq`, a.ID)
	if err != nil {
		return err
	}
	var ws []waiting
	for rows.Next() {
		var w waiting
		var seen int64
		if err := rows.Scan(&w.seq, &w.msgID, &w.chat, &w.class, &seen); err != nil {
			rows.Close()
			return err
		}
		w.seen = time.Unix(seen, 0)
		ws = append(ws, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ws) == 0 {
		return err
	}

	type span struct{ first, last time.Time }
	chats, classes := map[string]span{}, map[string]span{}
	widen := func(m map[string]span, k string, t time.Time) {
		sp, ok := m[k]
		if !ok || t.Before(sp.first) {
			sp.first = t
		}
		if t.After(sp.last) {
			sp.last = t
		}
		m[k] = sp
	}
	for _, w := range ws {
		if w.class == immediate {
			widen(chats, w.chat, w.seen)
		} else {
			widen(classes, w.class, w.seen)
		}
	}
	now, t := s.now(), s.Timing
	isDue := func(w waiting) bool {
		switch w.class {
		case immediate:
			sp := chats[w.chat]
			return now.Sub(sp.last) >= t.Quiet || now.Sub(sp.first) >= t.MaxWait
		case batched:
			return now.Sub(classes[batched].first) >= t.Batch
		default:
			return now.Sub(classes[digest].first) >= t.Digest
		}
	}
	var due []waiting
	var evs []model.Event
	kind := ""
	for _, w := range ws {
		if isDue(w) {
			due = append(due, w)
			evs = append(evs, model.Event{Seq: w.seq, Kind: model.EventMessage, ChatJID: w.chat, MessageID: w.msgID})
			if rank[w.class] > rank[kind] {
				kind = w.class
			}
		}
	}
	if len(due) == 0 {
		return nil
	}

	msgs, err := mcp.RenderEvents(ctx, s.deps, a, evs)
	if err != nil {
		return err
	}
	body, err := json.Marshal(delivery{Type: kind, Agent: a.Name, SentAt: now.UTC(), Messages: msgs,
		LatestSeq: strconv.FormatInt(due[len(due)-1].seq, 10)})
	if err != nil {
		return err
	}
	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	batchID := int64(-1)
	if len(msgs) > 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO webhook_batches(agent_id, created_at, kind, body, status, next_attempt_at)
			VALUES(?, ?, ?, ?, ?, ?)`, a.ID, now.Unix(), kind, body, statusPending, now.Unix())
		if err != nil {
			return err
		}
		if batchID, err = res.LastInsertId(); err != nil {
			return err
		}
	}
	for _, w := range due {
		if _, err := tx.ExecContext(ctx, `UPDATE webhook_events SET batch_id = ? WHERE agent_id = ? AND seq = ?`, batchID, a.ID, w.seq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type batch struct {
	id, agentID int64
	body        []byte
	attempts    int
	created     time.Time
}

// deliver sends every pending batch whose next attempt is due, and schedules retries.
func (s *Service) deliver(ctx context.Context) error {
	rows, err := s.db().QueryContext(ctx, `SELECT id, agent_id, body, attempts, created_at FROM webhook_batches
		WHERE status = ? AND next_attempt_at <= ? ORDER BY id`, statusPending, s.now().Unix())
	if err != nil {
		return err
	}
	var bs []batch
	for rows.Next() {
		var b batch
		var created int64
		if err := rows.Scan(&b.id, &b.agentID, &b.body, &b.attempts, &created); err != nil {
			rows.Close()
			return err
		}
		b.created = time.Unix(created, 0)
		bs = append(bs, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, b := range bs {
		a, ok, err := s.deps.Store.Agent(ctx, b.agentID)
		if err != nil {
			return err
		}
		if !ok || !hasWebhook(a) {
			if err := s.drop(ctx, b, a.Name, "agent revoked or webhook removed"); err != nil {
				return err
			}
			continue
		}
		perr := s.post(ctx, a, b.body)
		if ctx.Err() != nil {
			return nil // shutting down: the batch stays pending and is retried after the restart
		}
		now := s.now()
		b.attempts++
		if perr == nil {
			_, err = s.db().ExecContext(ctx, `UPDATE webhook_batches SET status = ?, attempts = ?, sent_at = ?, last_error = '' WHERE id = ?`,
				statusSent, b.attempts, now.Unix(), b.id)
		} else if now.Sub(b.created) >= s.Timing.GiveUp {
			err = s.drop(ctx, b, a.Name, perr.Error())
		} else {
			slog.Warn("webhook delivery failed; will retry", "agent", a.Name, "batch", b.id, "attempt", b.attempts, "err", perr)
			_, err = s.db().ExecContext(ctx, `UPDATE webhook_batches SET attempts = ?, next_attempt_at = ?, last_error = ? WHERE id = ?`,
				b.attempts, now.Add(s.backoff(b.attempts)).Unix(), perr.Error(), b.id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// backoff is the wait after the n-th failed attempt: FirstRetry, doubling, capped at MaxRetry.
func (s *Service) backoff(n int) time.Duration {
	d := s.Timing.FirstRetry
	for i := 1; i < n && d < s.Timing.MaxRetry; i++ {
		d *= 2
	}
	return min(d, s.Timing.MaxRetry)
}

// drop gives up on a batch, with one audit entry.
func (s *Service) drop(ctx context.Context, b batch, agent, reason string) error {
	slog.Warn("webhook batch dropped", "agent", agent, "batch", b.id, "attempts", b.attempts, "reason", reason)
	if _, err := s.db().ExecContext(ctx, `UPDATE webhook_batches SET status = ?, attempts = ?, last_error = ? WHERE id = ?`,
		statusDropped, b.attempts, reason, b.id); err != nil {
		return err
	}
	detail, _ := json.Marshal(map[string]any{"batch_id": b.id, "attempts": b.attempts, "error": reason})
	return s.deps.Store.Audit(ctx, model.AuditEntry{At: s.now(), Actor: model.ActorEvents, Action: model.ActionWebhookDropped, Target: agent, Detail: detail})
}

// post sends one signed delivery. Any non-2xx status is an error.
func (s *Service) post(ctx context.Context, a model.Agent, body []byte) error {
	ts := strconv.FormatInt(s.now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "github.com/bitterbit/wa-readonly-mcp/"+s.deps.Version)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Signature", "sha256="+Sign(a.WebhookSecret, ts, body))
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webhook answered %s", resp.Status)
	}
	return nil
}
