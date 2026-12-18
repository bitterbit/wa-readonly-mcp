// Package mcp is the MCP server (streamable HTTP) agents talk to: bearer-token auth,
// the read tools, get_updates, demote/annotate, and an audit entry for every call.
//
// CONTRACT: Deps, Handler, UpdatesResponse and Updates are fixed by the lead.
// Bodies are stubs until the mcp agent implements them (wave 1).
package mcp

import (
	"context"
	"net/http"

	"wa-readonly-mcp/internal/model"
	"wa-readonly-mcp/internal/store"
)

type Deps struct {
	Store   *store.Store
	WA      model.WA
	Version string
}

// Handler serves MCP over streamable HTTP. Every request needs "Authorization: Bearer <token>"
// (store.AgentByToken); unknown or revoked tokens get 401.
// STUB.
func Handler(d Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "mcp: not implemented yet", http.StatusNotImplemented)
	})
}

// UpdatesResponse is the body of get_updates, and of every webhook delivery
// (events adds its own envelope fields around it).
type UpdatesResponse struct {
	Messages []model.RenderedMessage `json:"messages"`
	Cursor   string                  `json:"cursor"` // pass back to get the next page
	More     bool                    `json:"more"`   // true if more events are waiting
}

// Updates renders outbox events after cursor for one agent: ceiling, exclusions and
// trust rendering applied, one nonce per call. internal/events calls it so webhook bodies
// match get_updates exactly.
// STUB.
func Updates(ctx context.Context, d Deps, a model.Agent, cursor string, limit int) (UpdatesResponse, error) {
	return UpdatesResponse{Cursor: cursor}, nil
}
