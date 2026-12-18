// Package mcp is the MCP server (streamable HTTP) agents talk to: bearer-token auth,
// the read tools, get_updates, demote/annotate, and an audit entry for every call.
//
// CONTRACT: Deps, Handler, UpdatesResponse and Updates are fixed by the lead.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

type Deps struct {
	Store   *store.Store
	WA      model.WA
	Version string
}

// Handler serves MCP over streamable HTTP. Every request needs "Authorization: Bearer <token>"
// (store.AgentByToken); unknown or revoked tokens get 401.
func Handler(d Deps) http.Handler {
	srv := newServer(d)
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The SDK's DNS-rebinding check rejects loopback requests with a non-local Host header,
		// which breaks a tunnel in front of a local listener. Every request carries a bearer
		// token a browser page can't know, so the check adds nothing here.
		DisableLocalhostProtection: true,
	})
	verify := func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		a, ok, err := d.Store.AgentByToken(ctx, token)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: strconv.FormatInt(a.ID, 10), Extra: map[string]any{agentKey: a}}, nil
	}
	return auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
}

const agentKey = "agent"

// agentOf returns the authenticated agent of a tool call (set by Handler's token check).
func agentOf(req *sdk.CallToolRequest) (model.Agent, error) {
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		if a, ok := req.Extra.TokenInfo.Extra[agentKey].(model.Agent); ok {
			return a, nil
		}
	}
	return model.Agent{}, errors.New("unauthenticated")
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
//
// An empty cursor starts from the events of the last 24 hours. Several events for one message
// (message, then edit) render it once, in its current state. The returned cursor is the seq of
// the last event scanned, even when every event was filtered out.
func Updates(ctx context.Context, d Deps, a model.Agent, cursor string, limit int) (UpdatesResponse, error) {
	limit = clamp(limit, 50, 200)
	var after int64
	var cutoff time.Time
	if cursor == "" {
		cutoff = time.Now().Add(-24 * time.Hour)
	} else {
		var err error
		if after, err = strconv.ParseInt(cursor, 10, 64); err != nil || after < 0 {
			return UpdatesResponse{}, errors.New("invalid cursor")
		}
	}
	v := newView(d, a)
	resp := UpdatesResponse{Messages: []model.RenderedMessage{}}
	seen := map[int64]bool{}
	last := after
scan:
	for {
		evs, err := d.Store.EventsAfter(ctx, last, 200)
		if err != nil {
			return resp, err
		}
		if len(evs) == 0 {
			break
		}
		for _, e := range evs {
			if len(resp.Messages) >= limit {
				break scan
			}
			last = e.Seq
			if e.At.Before(cutoff) || seen[e.MessageID] {
				continue
			}
			seen[e.MessageID] = true
			m, ok, err := d.Store.Message(ctx, e.MessageID)
			if err != nil {
				return resp, err
			}
			if !ok {
				continue
			}
			rm, ok, err := v.render(ctx, m)
			if err != nil {
				return resp, err
			}
			if ok {
				resp.Messages = append(resp.Messages, rm)
			}
		}
	}
	next, err := d.Store.EventsAfter(ctx, last, 1)
	if err != nil {
		return resp, err
	}
	resp.Cursor, resp.More = strconv.FormatInt(last, 10), len(next) > 0
	return resp, nil
}

// clamp applies a default (for 0 or less) and a maximum to a limit argument.
func clamp(n, def, max int) int {
	if n <= 0 {
		return def
	}
	return min(n, max)
}

// errNotFound is the one answer for anything missing or above the agent's ceiling,
// so an agent can't tell the two apart. It never echoes the argument.
func errNotFound(what string) error { return fmt.Errorf("%s not found", what) }

// RenderEvents renders the given outbox events for one agent exactly as get_updates would:
// invisible chats dropped, one render per message in its current state, one nonce for the batch.
// internal/events uses it for webhook bodies.
func RenderEvents(ctx context.Context, d Deps, a model.Agent, evs []model.Event) ([]model.RenderedMessage, error) {
	v := newView(d, a)
	out := []model.RenderedMessage{}
	seen := map[int64]bool{}
	for _, e := range evs {
		if seen[e.MessageID] {
			continue
		}
		seen[e.MessageID] = true
		m, ok, err := d.Store.Message(ctx, e.MessageID)
		if err != nil {
			return out, err
		}
		if !ok {
			continue
		}
		rm, ok, err := v.render(ctx, m)
		if err != nil {
			return out, err
		}
		if ok {
			out = append(out, rm)
		}
	}
	return out, nil
}
