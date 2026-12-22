package mcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bitterbit/wa-readonly-mcp/internal/mcp"
	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/replay"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

// Fixture chats (fixtures/synthetic.json) and the tier trust gives them.
const (
	friends  = "120363000000000001@g.us"     // priority (admin label)
	carol    = "15555550103@s.whatsapp.net"  // known (saved contact)
	building = "120363000000000002@g.us"     // real (admin posted)
	frank    = "447700900123@s.whatsapp.net" // unknown (never replied, not saved)
	spamDM   = "447700900666@s.whatsapp.net" // spam (label)
	vip      = "120363000000000003@g.us"     // unknown (stranger's group)
)

type harness struct {
	st  *store.Store
	srv *httptest.Server
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := replay.LoadFile(ctx, "../../fixtures/synthetic.json", st, st); err != nil {
		t.Fatal(err)
	}
	admin, _ := st.Admin(ctx)
	srv := httptest.NewServer(mcp.Handler(mcp.Deps{Store: st, WA: replay.WA{Admin: admin, Version: "test"}, Version: "test"}))
	t.Cleanup(func() { srv.Close(); st.Close() })
	return &harness{st: st, srv: srv}
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// session creates an agent with this ceiling and connects an SDK client as it.
func (h *harness) session(t *testing.T, name string, min model.Tier) *sdk.ClientSession {
	t.Helper()
	_, tok, err := h.st.CreateAgent(context.Background(), name, min)
	if err != nil {
		t.Fatal(err)
	}
	return h.connect(t, tok)
}

// connect opens an SDK client session with this bearer token.
func (h *harness) connect(t *testing.T, tok string) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: h.srv.URL, HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func (h *harness) msgID(t *testing.T, chat, wa string) int64 {
	m, ok, err := h.st.MessageByWA(context.Background(), chat, wa)
	if err != nil || !ok {
		t.Fatalf("fixture message %s: %v", wa, err)
	}
	return m.ID
}

type call struct {
	tool string
	args map[string]any
}

// everyTool calls each tool at least once, aimed at every fixture chat where a tool takes one.
func (h *harness) everyTool(t *testing.T) []call {
	chats := []string{friends, carol, building, frank, spamDM, vip}
	calls := []call{
		{"get_updates", nil},
		{"get_updates", map[string]any{"cursor": "0", "limit": 200}},
		{"get_updates", map[string]any{"since": "2000-01-01T00:00:00Z", "limit": 200}},
		{"list_chats", nil},
		{"get_status", nil},
		{"search_contacts", map[string]any{"query": "a"}},
		{"search_contacts", map[string]any{"query": "Prize"}},
		{"search_contacts", map[string]any{"query": "SPAMCANARY"}},
	}
	for _, q := range []string{"ladder", "bike", "VIP", "SPAMCANARY", "Earn", "Congratulations", "Friday"} {
		calls = append(calls, call{"search_messages", map[string]any{"query": q}})
	}
	for _, c := range chats {
		calls = append(calls,
			call{"get_messages", map[string]any{"chat": c}},
			call{"get_contact", map[string]any{"jid": c}},
			call{"search_messages", map[string]any{"query": "the", "chat": c}},
			call{"annotate", map[string]any{"jid": c, "note": "AGENTCANARY note"}},
		)
	}
	for _, m := range []struct{ chat, wa string }{{friends, "FX004"}, {carol, "FX103"}, {frank, "FX302"}, {spamDM, "FX401"}, {building, "FX204"}, {vip, "FX501"}} {
		calls = append(calls, call{"get_media", map[string]any{"message_id": h.msgID(t, m.chat, m.wa)}})
	}
	calls = append(calls, call{"get_contact", map[string]any{"jid": "15555550104@s.whatsapp.net"}}, call{"get_contact", map[string]any{"jid": carol}})
	// Demote last: it changes what later calls would see.
	for _, c := range chats {
		calls = append(calls, call{"demote", map[string]any{"jid": c, "tier": "spam", "reason": "AGENTCANARY reason"}})
	}
	// Now spam: shows the verdict, which must not carry the agent's reason.
	return append(calls, call{"get_messages", map[string]any{"chat": carol}})
}

// run makes the call and returns everything the agent got back, as text.
func run(t *testing.T, cs *sdk.ClientSession, c call) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: c.tool, Arguments: c.args})
	if err != nil {
		return "protocol error: " + err.Error(), true
	}
	var b strings.Builder
	for _, ct := range res.Content {
		switch ct := ct.(type) {
		case *sdk.TextContent:
			b.WriteString(ct.Text)
		case *sdk.ImageContent:
			b.Write(ct.Data)
		case *sdk.AudioContent:
			b.Write(ct.Data)
		case *sdk.EmbeddedResource:
			b.Write(ct.Resource.Blob)
		default:
			fmt.Fprintf(&b, "%v", ct)
		}
	}
	return b.String(), res.IsError
}

// Acceptance 1: an agent with ceiling `known` gets nothing from the real and unknown
// fixture chats (nor the spam one) through any tool.
func TestCeilingHolds(t *testing.T) {
	h := newHarness(t)
	cs := h.session(t, "known-agent", model.TierKnown)
	// The visible chats are really there (checked first: everyTool ends with demotes).
	out, _ := run(t, cs, call{"list_chats", nil})
	if !strings.Contains(out, friends) || !strings.Contains(out, carol) {
		t.Errorf("list_chats misses visible chats: %s", out)
	}
	hidden := []string{building, frank, spamDM, vip, "447700900666", "447700900123", "Building 12", "Crypto", "ladder", "bike", "SPAMCANARY"}
	for _, c := range h.everyTool(t) {
		out, _ := run(t, cs, c)
		for _, s := range hidden {
			if strings.Contains(out, s) {
				t.Errorf("%s %v leaked %q: %s", c.tool, c.args, s, out)
			}
		}
	}
	// Hidden looks exactly like missing.
	for _, c := range []call{
		{"get_messages", map[string]any{"chat": frank}},
		{"get_messages", map[string]any{"chat": "19999999999@s.whatsapp.net"}},
	} {
		if out, isErr := run(t, cs, c); !isErr || !strings.Contains(out, "chat not found") {
			t.Errorf("%s %v = %q; want chat not found", c.tool, c.args, out)
		}
	}
}

// Acceptance 2: even an agent whose ceiling is `spam` never sees spam content.
func TestSpamNeverLeaks(t *testing.T) {
	h := newHarness(t)
	cs := h.session(t, "spam-agent", model.TierSpam)
	sawSpam := false
	for _, c := range h.everyTool(t) {
		out, _ := run(t, cs, c)
		for _, s := range []string{"SPAMCANARY", "AGENTCANARY"} { // spam text, and agent notes and reasons
			if strings.Contains(out, s) {
				t.Errorf("%s %v leaked %s: %s", c.tool, c.args, s, out)
			}
		}
		sawSpam = sawSpam || strings.Contains(out, spamDM)
	}
	if !sawSpam {
		t.Error("the spam chat never showed up, even as metadata; the test isn't exercising it")
	}
}

// Acceptance 3: no token, a wrong token or a revoked token gets 401.
func TestAuth(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, tok, err := h.st.CreateAgent(ctx, "revoked", model.TierKnown)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.RevokeAgent(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for name, auth := range map[string]string{"none": "", "wrong": "Bearer wro_nope", "revoked": "Bearer " + tok} {
		req, _ := http.NewRequest("POST", h.srv.URL, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s token: status %d; want 401", name, resp.StatusCode)
		}
	}
}

// Promotions: opt-in per agent, up to priority, never over an admin's label; hidden people are
// findable by saved name or number only, never by the name a stranger set; hidden groups by their
// name or by a matched member, never with their messages.
func TestPromote(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	up := func(jid, tier string) call {
		return call{"promote", map[string]any{"jid": jid, "tier": tier, "reason": "admin asked in chat"}}
	}

	off := h.session(t, "no-promote", model.TierKnown)
	if out, isErr := run(t, off, up(frank, "known")); !isErr || !strings.Contains(out, "off for this agent") {
		t.Errorf("promote without opt-in = %q", out)
	}
	if out, _ := run(t, off, call{"search_contacts", map[string]any{"query": "447700900123"}}); strings.Contains(out, frank) {
		t.Errorf("hidden contact listed to an agent without promote: %s", out)
	}

	a, tok, err := h.st.CreateAgent(ctx, "promoter", model.TierKnown)
	if err != nil {
		t.Fatal(err)
	}
	a.CanPromote = true
	if err := h.st.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	on := h.connect(t, tok)

	out, _ := run(t, on, call{"search_contacts", map[string]any{"query": "447700900123"}})
	if !strings.Contains(out, frank) || !strings.Contains(out, `"hidden":true`) || strings.Contains(out, "Frank") {
		t.Errorf("hidden search by number = %s; want frank, hidden, no push name", out)
	}
	if out, _ := run(t, on, call{"search_contacts", map[string]any{"query": "Frank"}}); strings.Contains(out, frank) {
		t.Errorf("hidden contact matched by its push name: %s", out)
	}

	// Hidden groups: by name, and through a member the search matched. JID, name and tier only.
	search := func(cs *sdk.ClientSession, q string) string {
		out, _ := run(t, cs, call{"search_contacts", map[string]any{"query": q}})
		return out
	}
	if out := search(on, "Building 12"); !strings.Contains(out, building) || !strings.Contains(out, `"hidden":true`) ||
		!strings.Contains(out, `"is_group":true`) || strings.Contains(out, "ladder") {
		t.Errorf("hidden group by name = %s; want building, hidden, a group, no messages", out)
	}
	if out := search(on, "Alice"); !strings.Contains(out, building) || !strings.Contains(out, `"shared_with":"15555550101@s.whatsapp.net"`) {
		t.Errorf("hidden group through a member = %s; want building shared with Alice", out)
	}
	if out := search(on, "Friends"); !strings.Contains(out, friends) || strings.Contains(out, `"hidden"`) {
		t.Errorf("visible group by name = %s; want friends, not hidden", out)
	}
	for _, q := range []string{"Building 12", "Alice"} {
		if out := search(off, q); strings.Contains(out, building) {
			t.Errorf("hidden group listed to an agent without promote (%q): %s", q, out)
		}
	}
	for _, q := range []string{"", "%", "_"} {
		if out := search(on, q); strings.Contains(out, building) {
			t.Errorf("hidden group listed without a guess at its name (%q): %s", q, out)
		}
	}
	a.ExcludedChats = []string{building}
	if err := h.st.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if out := search(on, "Building 12"); strings.Contains(out, building) {
		t.Errorf("excluded group listed: %s", out)
	}
	if out, isErr := run(t, on, up(building, "known")); !isErr {
		t.Errorf("promote of an excluded group allowed: %s", out)
	}
	a.ExcludedChats = nil
	if err := h.st.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetLabel(ctx, model.Label{JID: vip, Tier: model.TierSpam, Source: model.SourceAgent, SetBy: "test"}); err != nil {
		t.Fatal(err)
	}
	if out := search(on, "Crypto"); strings.Contains(out, vip) {
		t.Errorf("spam group listed by its name: %s", out)
	}
	if err := h.st.ClearLabel(ctx, vip, "test"); err != nil {
		t.Fatal(err)
	}

	// Priority is allowed now (the old name "inner" still parses to it).
	if out, isErr := run(t, on, up(vip, "inner")); isErr {
		t.Fatalf("promote vip to priority: %s", out)
	}
	if out, isErr := run(t, on, call{"get_messages", map[string]any{"chat": vip}}); isErr {
		t.Errorf("vip not visible after promote: %s", out)
	}
	if l, err := h.st.Label(ctx, vip); err != nil || l == nil || l.Tier != model.TierPriority || l.Source != "agent" {
		t.Errorf("label after promote to priority = %+v, %v", l, err)
	}
	if out, isErr := run(t, on, up(vip, "known")); !isErr {
		t.Errorf("promote to a lower tier allowed: %s", out)
	}
	if err := h.st.SetLabel(ctx, model.Label{JID: building, Tier: model.TierUnknown, Source: "admin", SetBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	if out, isErr := run(t, on, up(building, "known")); !isErr || !strings.Contains(out, "admin set") {
		t.Errorf("promote over an admin label = %q", out)
	}

	if out, isErr := run(t, on, up(frank, "known")); isErr {
		t.Fatalf("promote frank: %s", out)
	}
	if out, isErr := run(t, on, call{"get_messages", map[string]any{"chat": frank}}); isErr {
		t.Errorf("frank not visible after promote: %s", out)
	}
	l, err := h.st.Label(ctx, frank)
	if err != nil || l == nil || l.Source != "agent" || l.SetBy != "promoter" || l.Tier != model.TierKnown {
		t.Errorf("label after promote = %+v, %v", l, err)
	}

	// promote_temporarily: its own opt-in; raises a number before it writes, and falls back when it ends.
	const courier = "972500000001@s.whatsapp.net"
	wait := call{"promote_temporarily", map[string]any{"jid": courier, "tier": "known", "reason": "admin expects a courier"}}
	if out, isErr := run(t, on, wait); !isErr || !strings.Contains(out, "off for this agent") {
		t.Errorf("promote_temporarily without opt-in = %q", out)
	}
	ea, etok, err := h.st.CreateAgent(ctx, "expecter", model.TierKnown)
	if err != nil {
		t.Fatal(err)
	}
	ea.CanPromoteTemp = true
	if err := h.st.UpdateAgent(ctx, ea); err != nil {
		t.Fatal(err)
	}
	ex := h.connect(t, etok)
	// An excluded number gets the same answer, so the agent can't tell, and nothing is saved.
	ea.ExcludedChats = []string{courier}
	if err := h.st.UpdateAgent(ctx, ea); err != nil {
		t.Fatal(err)
	}
	if out, isErr := run(t, ex, wait); isErr {
		t.Errorf("promote_temporarily of an excluded number = %s", out)
	}
	if l, err := h.st.Label(ctx, courier); err != nil || l != nil {
		t.Errorf("label saved for an excluded number: %+v, %v", l, err)
	}
	ea.ExcludedChats = nil
	if err := h.st.UpdateAgent(ctx, ea); err != nil {
		t.Fatal(err)
	}
	if out, isErr := run(t, ex, wait); isErr {
		t.Fatalf("promote_temporarily = %s", out)
	}
	if err := h.st.AddMessage(ctx, model.Message{ChatJID: courier, SenderJID: courier, WAID: "courier-1",
		Time: time.Now(), Kind: model.KindText, Text: "at your door"}); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(t, ex, call{"get_updates", nil}); !strings.Contains(out, "at your door") {
		t.Errorf("expected number's first message not in get_updates: %s", out)
	}
	// It never replaces a lasting label: it needs no promote rights, so it must not undo a demotion.
	if err := h.st.SetLabel(ctx, model.Label{JID: courier, Tier: model.TierSpam, Source: model.SourceAgent, SetBy: "test"}); err != nil {
		t.Fatal(err)
	}
	if out, isErr := run(t, ex, wait); isErr {
		t.Fatalf("promote_temporarily over a demotion = %s", out)
	}
	if out, isErr := run(t, ex, call{"get_messages", map[string]any{"chat": courier}}); !isErr {
		t.Errorf("temporary promotion undid a demotion to spam: %s", out)
	}
	if err := h.st.SetLabel(ctx, model.Label{JID: courier, Tier: model.TierKnown, Source: model.SourceAgent, SetBy: "test",
		ExpiresAt: time.Now().Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if out, isErr := run(t, ex, call{"get_messages", map[string]any{"chat": courier}}); !isErr {
		t.Errorf("courier still visible after its label ended: %s", out)
	}
}
