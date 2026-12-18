package admin

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

// Made-up people: a saved contact (known), a stranger (unknown) and a group (unknown).
const (
	pSaved    = "15555550101@s.whatsapp.net"
	pStranger = "15555550105@s.whatsapp.net"
	pGroup    = "120363000000000002@g.us"
)

func seed(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	for _, err := range []error{
		st.SetOwner(ctx, "15555550100@s.whatsapp.net"),
		st.UpsertContact(ctx, model.Contact{JID: pSaved, SavedName: "Alice Example"}),
		st.UpsertContact(ctx, model.Contact{JID: pStranger, PushName: "Erin <b>bold</b>"}),
		st.UpsertChat(ctx, model.Chat{JID: pGroup, Name: "Building 12", IsGroup: true}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, jid := range []string{pSaved, pStranger, pGroup} {
		m := model.Message{ChatJID: jid, WAID: "W" + jid[:4], SenderJID: pStranger, Time: time.Now().Add(-time.Duration(i+1) * time.Hour), Kind: model.KindText, Text: "hi"}
		if err := st.AddMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
}

func tierOf(t *testing.T, st *store.Store, jid string) string {
	t.Helper()
	l, err := st.Label(context.Background(), jid)
	if err != nil {
		t.Fatal(err)
	}
	if l == nil {
		return "auto"
	}
	return l.Tier.String()
}

var sameOrigin = map[string]string{"Origin": origin}

func TestPeoplePages(t *testing.T) {
	h, st := newHandler(t)
	seed(t, st)
	c := setup(t, h)
	for path, want := range map[string][]string{
		"/people":                      {"Alice Example", "Saved in contacts", "Erin &lt;b&gt;bold&lt;/b&gt;", "Building 12", "Active <span", "0 members · 3h"},
		"/people?tab=all&why=dm.saved": {"Alice Example", "Saved in contacts <span"},
		"/people?q=erin":               {"Erin &lt;b&gt;", "“erin”"},
		"/people/" + pStranger:         {"Not saved, never replied", "current · automatic", "Erin &lt;b&gt;bold&lt;/b&gt;", "group-has-[.alt:checked]/trust:flex"},
		"/people/" + pGroup:            {"You never posted", "Members"},
	} {
		w := do(h, "GET", path, nil, nil, c)
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
		for _, s := range want {
			if !strings.Contains(body, s) {
				t.Errorf("GET %s: missing %q", path, s)
			}
		}
		if strings.Contains(body, "<b>bold") {
			t.Errorf("GET %s: an untrusted name was not escaped", path)
		}
	}
	if w := do(h, "GET", "/people?tab=all&why=dm.saved", nil, nil, c); strings.Contains(w.Body.String(), "Building 12") {
		t.Error("why filter: a group is listed under dm.saved")
	}
}

func TestBulkRaiseConfirms(t *testing.T) {
	h, st := newHandler(t)
	seed(t, st)
	c := setup(t, h)
	both := url.Values{"jid": {pSaved, pStranger}, "tier": {"real"}, "back": {"/people?tab=all"}}

	// known -> real and unknown -> real: one raise, so it asks first and changes nothing.
	w := do(h, "POST", "/people/tier", both, sameOrigin, c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Raise 1 of 2 to real?") {
		t.Fatalf("bulk raise: got %d, want the confirm page: %s", w.Code, w.Body)
	}
	if tierOf(t, st, pSaved)+tierOf(t, st, pStranger) != "autoauto" {
		t.Fatal("the confirm page changed tiers")
	}
	both.Set("confirm", "1")
	w = do(h, "POST", "/people/tier", both, sameOrigin, c)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/people?") || !strings.Contains(loc, "batch=") || !strings.Contains(loc, "tab=all") {
		t.Fatalf("confirmed: %d -> %q", w.Code, loc)
	}
	if tierOf(t, st, pSaved)+" "+tierOf(t, st, pStranger) != "real real" {
		t.Fatal("confirmed bulk change not applied")
	}

	// Lowering in bulk applies at once.
	w = do(h, "POST", "/people/tier", url.Values{"jid": {pSaved, pStranger}, "tier": {"spam"}}, sameOrigin, c)
	if w.Code != http.StatusSeeOther || tierOf(t, st, pSaved)+" "+tierOf(t, st, pStranger) != "spam spam" {
		t.Fatalf("bulk lower: %d, tiers %s %s", w.Code, tierOf(t, st, pSaved), tierOf(t, st, pStranger))
	}

	// A row's own button wins over checked boxes, and a single raise applies at once.
	w = do(h, "POST", "/people/tier", url.Values{"jid": {pSaved, pStranger}, "tier": {"spam"}, "one": {"priority " + pGroup}}, sameOrigin, c)
	if w.Code != http.StatusSeeOther || tierOf(t, st, pGroup) != "priority" || tierOf(t, st, pSaved) != "spam" {
		t.Fatalf("row button: %d, group %s", w.Code, tierOf(t, st, pGroup))
	}
}

func TestSaveAndUndo(t *testing.T) {
	h, st := newHandler(t)
	seed(t, st)
	c := setup(t, h)
	back := "/people/" + pStranger
	w := do(h, "POST", "/people/tier", url.Values{"jid": {pStranger}, "tier": {"spam"}, "reason": {"crypto scam"}, "back": {back}}, sameOrigin, c)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, back+"?batch=") {
		t.Fatalf("save: %d -> %q", w.Code, loc)
	}
	page := do(h, "GET", loc, nil, nil, c).Body.String()
	for _, s := range []string{"Saved", "Undo", "set by you · “crypto scam”", "back to the rule: unknown"} {
		if !strings.Contains(page, s) {
			t.Errorf("after save: missing %q", s)
		}
	}
	batch := strings.TrimPrefix(loc, back+"?batch=")
	w = do(h, "POST", "/people/undo", url.Values{"batch": {batch}, "back": {back}}, sameOrigin, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != back+"?undone=1" || tierOf(t, st, pStranger) != "auto" {
		t.Fatalf("undo: %d -> %q, tier %s", w.Code, w.Header().Get("Location"), tierOf(t, st, pStranger))
	}
	// Undoing again is refused: the chat changed since (by the undo itself).
	w = do(h, "POST", "/people/undo", url.Values{"batch": {batch}, "back": {back}}, sameOrigin, c)
	if loc := w.Header().Get("Location"); loc != back+"?undo=changed" {
		t.Fatalf("second undo: -> %q", loc)
	}
	if page := do(h, "GET", back+"?undo=changed", nil, nil, c).Body.String(); !strings.Contains(page, "Can&#39;t undo") {
		t.Error("refused undo: no message")
	}
}

func TestAuditTierFilter(t *testing.T) {
	h, st := newHandler(t)
	seed(t, st)
	c := setup(t, h)
	ctx := context.Background()
	if err := st.SetLabel(ctx, model.Label{JID: pSaved, Tier: model.TierReal, Source: "agent", SetBy: "test-agent", Reason: "colleague"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyTiers(ctx, []store.TierChange{{JID: pStranger, Label: &model.Label{Tier: model.TierSpam, Source: "owner", SetBy: "owner"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyTiers(ctx, []store.TierChange{{JID: pSaved}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Audit(ctx, model.AuditEntry{Actor: "test-agent", Action: "list_chats"}); err != nil {
		t.Fatal(err)
	}

	body := do(h, "GET", "/audit?kind=tiers", nil, nil, c).Body.String()
	strip := func(s string) string { // collapse tags and whitespace so the test reads like the page
		var b strings.Builder
		in := false
		for _, r := range s {
			switch {
			case r == '<':
				in = true
			case r == '>':
				in = false
				b.WriteRune(' ')
			case !in:
				b.WriteRune(r)
			}
		}
		return strings.Join(strings.Fields(b.String()), " ")
	}
	text := strip(body)
	for _, want := range []string{
		"test-agent set Alice Example → real : “colleague”",
		"you set Erin &lt;b&gt;bold&lt;/b&gt; unknown → spam",
		"you reset Alice Example to automatic",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("tier filter: missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "list_chats") || strings.Contains(text, "agent.create") {
		t.Error("tier filter shows other actions")
	}
	if all := do(h, "GET", "/audit", nil, nil, c).Body.String(); !strings.Contains(all, "list_chats") || !strings.Contains(strip(all), "you set Erin") {
		t.Error("unfiltered audit: missing the MCP call or the readable tier row")
	}
}

func TestTierFilterAndNoOps(t *testing.T) {
	h, st := newHandler(t)
	seed(t, st)
	c := setup(t, h)

	// The filter lists one tier, and the bulk bar drops the button that would be a no-op.
	w := do(h, "GET", "/people?tab=all&tier=unknown", nil, nil, c)
	body := w.Body.String()
	if !strings.Contains(body, "Erin &lt;b&gt;") || strings.Contains(body, "Alice Example") {
		t.Fatalf("tier filter: wrong rows")
	}
	if strings.Contains(body, `<button name="tier" value="unknown"`) || !strings.Contains(body, `<button name="tier" value="known"`) {
		t.Error("bulk bar: the filtered tier's button should be hidden, the others shown")
	}
	if !strings.Contains(body, `href="/people?tab=all"`) {
		t.Error("the chosen chip should link back to every tier")
	}

	// known + unknown -> unknown: only the known one changes; the flash says one was skipped.
	w = do(h, "POST", "/people/tier", url.Values{"jid": {pSaved, pStranger}, "tier": {"unknown"}, "back": {"/people?tab=all"}}, sameOrigin, c)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.Contains(loc, "batch=") || !strings.Contains(loc, "same=1") {
		t.Fatalf("partial no-op: %d -> %q", w.Code, loc)
	}
	if tierOf(t, st, pSaved)+" "+tierOf(t, st, pStranger) != "unknown auto" {
		t.Fatalf("partial no-op: tiers %s %s, want unknown auto", tierOf(t, st, pSaved), tierOf(t, st, pStranger))
	}
	if body := do(h, "GET", loc, nil, nil, c).Body.String(); !strings.Contains(body, "1 already unknown, skipped") {
		t.Error("flash: missing the skipped count")
	}

	// Everything already there: no batch, nothing written, and a plain note.
	w = do(h, "POST", "/people/tier", url.Values{"jid": {pSaved, pStranger}, "tier": {"unknown"}, "back": {"/people?tab=all"}}, sameOrigin, c)
	loc = w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || strings.Contains(loc, "batch=") || !strings.Contains(loc, "same=2") {
		t.Fatalf("all no-op: %d -> %q", w.Code, loc)
	}
	if body := do(h, "GET", loc, nil, nil, c).Body.String(); !strings.Contains(body, "Nothing changed: all 2 were already unknown.") {
		t.Error("flash: missing the nothing-changed note")
	}

	// Automatic on a chat with no label is a no-op too.
	w = do(h, "POST", "/people/tier", url.Values{"jid": {pStranger}, "tier": {"automatic"}}, sameOrigin, c)
	if loc := w.Header().Get("Location"); strings.Contains(loc, "batch=") || !strings.Contains(loc, "same=1") {
		t.Fatalf("automatic no-op: %q", loc)
	}
}

func TestSelectAllAndLegend(t *testing.T) {
	h, st := newHandler(t)
	seed(t, st)
	c := setup(t, h)

	// Select all ticks every row on the page; the bulk bar's Clear reloads it with none ticked.
	body := do(h, "GET", "/people?tab=all&sel=all", nil, nil, c).Body.String()
	if strings.Count(body, `name="jid" value=`) != 3 || strings.Count(body, ` checked aria-label="Select`) != 3 || !strings.Contains(body, `<a href="/people?tab=all" class="ml-auto text-slate-500 hover:text-slate-900">Clear</a>`) {
		t.Fatalf("select all: rows not all ticked")
	}
	if body := do(h, "GET", "/people?tab=all", nil, nil, c).Body.String(); strings.Contains(body, ` checked aria-label="Select`) || !strings.Contains(body, "Select all") {
		t.Fatal("without sel=all nothing should be ticked")
	}
	// The legend spells out every tier where tiers are picked.
	for _, s := range []string{"reads everything, pings now", "reads it as untrusted, digest only", "sees only that a message came"} {
		if !strings.Contains(body, s) {
			t.Errorf("legend: missing %q", s)
		}
	}

	// "All N matching" applies to the list's filter on every page, not the posted rows:
	// tab all + tier unknown is the stranger and the group, never the saved (known) contact.
	f := url.Values{"every": {"1"}, "tab": {"all"}, "tier_filter": {"unknown"}, "why": {""}, "q": {""}, "tier": {"spam"}, "jid": {pStranger}}
	w := do(h, "POST", "/people/tier", f, sameOrigin, c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("every: %d %s", w.Code, w.Body)
	}
	if got := tierOf(t, st, pStranger) + " " + tierOf(t, st, pGroup) + " " + tierOf(t, st, pSaved); got != "spam spam auto" {
		t.Fatalf("every: tiers %s, want spam spam auto", got)
	}
	// A row's own button still means that one row only.
	f = url.Values{"every": {"1"}, "tab": {"all"}, "tier": {"real"}, "one": {"known " + pGroup}}
	if w := do(h, "POST", "/people/tier", f, sameOrigin, c); w.Code != http.StatusSeeOther || tierOf(t, st, pGroup) != "known" || tierOf(t, st, pStranger) != "spam" {
		t.Fatalf("row button with every: %d, group %s stranger %s", w.Code, tierOf(t, st, pGroup), tierOf(t, st, pStranger))
	}
}
