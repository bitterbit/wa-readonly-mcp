// Package admin is the owner's local web UI: pairing QR, health, tiers, agents and tokens,
// webhooks and the audit log. It is never exposed through the tunnel.
//
// CONTRACT: Deps and Handler are fixed by the lead. Body is a stub until the admin
// agent implements it (wave 2).
package admin

import (
	"context"
	"net/http"

	"wa-readonly-mcp/internal/events"
	"wa-readonly-mcp/internal/model"
	"wa-readonly-mcp/internal/store"
)

// Events is what the UI needs from internal/events (*events.Service implements it).
type Events interface {
	TestPing(ctx context.Context, agentID int64) error
	Health(ctx context.Context) (events.Health, error)
}

type Deps struct {
	Store   *store.Store
	WA      model.WA
	Events  Events
	Version string
}

// Handler serves the admin UI. The owner sets a password on first visit (stored hashed in kv).
// STUB.
func Handler(d Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "admin: not implemented yet", http.StatusNotImplemented)
	})
}
