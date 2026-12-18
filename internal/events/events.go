// Package events turns the outbox into webhook pings: the batcher (tier rules, debounce,
// digest) and the sender (HMAC signature, retries with backoff for 24 h). It owns the
// webhook_* tables in app.db.
//
// CONTRACT: New, Run and TestPing are fixed by the lead. Bodies are stubs until the
// events agent implements them (wave 2).
package events

import (
	"context"
	"net/http"
	"time"

	"wa-readonly-mcp/internal/mcp"
)

type Service struct {
	deps   mcp.Deps
	now    func() time.Time
	client *http.Client
}

// New creates the service. now is injectable for tests (fake clock).
func New(deps mcp.Deps, now func() time.Time, client *http.Client) *Service {
	if now == nil {
		now = time.Now
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Service{deps: deps, now: now, client: client}
}

// Run batches and delivers until ctx is done.
// STUB: does nothing.
func (s *Service) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// TestPing sends a signed test delivery to one agent's webhook now (admin UI button).
// STUB.
func (s *Service) TestPing(ctx context.Context, agentID int64) error { return nil }

// Health is shown on the admin UI's health page.
type Health struct {
	Pending  int       `json:"pending"` // batches waiting to be sent or retried
	Dropped  int       `json:"dropped"` // batches given up on after 24 h of retries
	LastSent time.Time `json:"last_sent,omitzero"`
}

// Health reports webhook delivery state.
// STUB.
func (s *Service) Health(ctx context.Context) (Health, error) { return Health{}, nil }
