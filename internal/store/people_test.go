package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// All data here is made up: 555-01xx numbers and example names.
const (
	owner    = "15555550100@s.whatsapp.net"
	saved    = "15555550101@s.whatsapp.net"  // saved, active: known
	replied  = "15555550102@s.whatsapp.net"  // not saved, owner replied, active: real
	stranger = "447700900123@s.whatsapp.net" // not saved, never replied, active: unknown
	oldDM    = "15555550104@s.whatsapp.net"  // saved, last active 60 days ago
	myGroup  = "120363000000000001@g.us"     // created by owner, priority label
	otherGrp = "120363000000000002@g.us"     // never posted: unknown
)

func testStore(t *testing.T) (*Store, time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Now()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetOwner(ctx, owner))
	must(st.UpsertContact(ctx, model.Contact{JID: saved, SavedName: "Alice Example", PushName: "Alice"}))
	must(st.UpsertContact(ctx, model.Contact{JID: oldDM, SavedName: "Dana Old"}))
	must(st.UpsertContact(ctx, model.Contact{JID: stranger, PushName: "Frank"}))
	must(st.UpsertChat(ctx, model.Chat{JID: myGroup, Name: "Friends", IsGroup: true, CreatedByMe: true}))
	must(st.UpsertChat(ctx, model.Chat{JID: otherGrp, Name: "Building 12", IsGroup: true}))
	must(st.SetGroupMembers(ctx, myGroup, []string{owner, saved, replied}))
	must(st.SetGroupMembers(ctx, otherGrp, []string{owner, saved, stranger, oldDM}))
	n := 0
	msg := func(chat, sender string, fromMe bool, ago time.Duration) {
		t.Helper()
		n++
		must(st.AddMessage(ctx, model.Message{ChatJID: chat, WAID: fmt.Sprintf("T%d", n), SenderJID: sender, FromMe: fromMe,
			Time: now.Add(-ago), Kind: model.KindText, Text: "hello"}))
	}
	msg(otherGrp, stranger, false, 6*time.Hour)
	msg(saved, saved, false, 5*time.Hour)
	msg(replied, replied, false, 4*time.Hour)
	msg(replied, owner, true, 4*time.Hour)
	msg(replied, owner, true, 3*time.Hour)
	msg(myGroup, saved, false, 3*time.Hour)
	msg(stranger, stranger, false, 2*time.Hour)
	msg(oldDM, oldDM, false, 60*24*time.Hour)
	msg(oldDM, owner, true, 60*24*time.Hour)
	must(st.SetLabel(ctx, model.Label{JID: myGroup, Tier: model.TierPriority, Source: "owner", SetBy: "owner", Reason: "close friends"}))
	return st, now
}

func jids(ps []Person) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.JID())
	}
	return out
}

func TestPeopleList(t *testing.T) {
	st, now := testStore(t)
	ctx := context.Background()
	list := func(q PeopleQuery) People {
		t.Helper()
		q.Now = now
		p, err := st.PeopleList(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	act := list(PeopleQuery{})
	if act.All != 6 || act.Active != 5 || act.TierCounts[model.TierPriority] != 1 {
		t.Fatalf("counts: all %d active %d priority %d, want 6 5 1", act.All, act.Active, act.TierCounts[model.TierPriority])
	}
	want := []string{stranger, myGroup, replied, saved, otherGrp} // newest first
	if got := jids(act.Rows); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("active rows = %v, want %v", got, want)
	}
	tiers := map[string]model.Tier{}
	for _, p := range list(PeopleQuery{Tab: "all"}).Rows {
		tiers[p.JID()] = p.Tier
	}
	for jid, want := range map[string]model.Tier{
		saved: model.TierKnown, replied: model.TierReal, stranger: model.TierUnknown, oldDM: model.TierKnown,
		myGroup: model.TierPriority, otherGrp: model.TierUnknown,
	} {
		if tiers[jid] != want {
			t.Errorf("%s: tier %v, want %v", jid, tiers[jid], want)
		}
	}
	if got := jids(list(PeopleQuery{Tab: "all", Tier: model.TierPriority}).Rows); fmt.Sprint(got) != fmt.Sprint([]string{myGroup}) {
		t.Errorf("priority rows = %v", got)
	}

	// Search: names case-insensitively, and the number typed with spaces.
	for q, want := range map[string]string{"alice": saved, "FRANK": stranger, "+44 7700 900": stranger, "building": otherGrp, "dana": oldDM} {
		got := list(PeopleQuery{Tab: "all", Search: q})
		if fmt.Sprint(jids(got.Rows)) != fmt.Sprint([]string{want}) || got.Total != 1 || got.All != 6 {
			t.Errorf("search %q: %v (total %d, all %d), want [%s]", q, jids(got.Rows), got.Total, got.All, want)
		}
	}
	// A name with no chat name falls back to the number.
	for _, p := range list(PeopleQuery{Tab: "all", Search: "5555550102"}).Rows {
		if p.Name != "+15555550102" {
			t.Errorf("fallback name = %q", p.Name)
		}
	}
}

func TestPeopleListPaging(t *testing.T) {
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	for i := range 120 {
		jid := fmt.Sprintf("1555560%04d@s.whatsapp.net", i)
		if err := st.AddMessage(ctx, model.Message{ChatJID: jid, WAID: "P", SenderJID: jid, Time: now.Add(-time.Duration(i) * time.Minute), Kind: model.KindText}); err != nil {
			t.Fatal(err)
		}
	}
	for page, want := range map[int]int{0: 50, 1: 50, 2: 20, 3: 0} {
		p, err := st.PeopleList(ctx, PeopleQuery{Tab: "all", Page: page, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Rows) != want || p.Total != 120 {
			t.Errorf("page %d: %d rows (total %d), want %d (120)", page, len(p.Rows), p.Total, want)
		}
		if want > 0 && p.Rows[0].JID() != fmt.Sprintf("1555560%04d@s.whatsapp.net", page*50) {
			t.Errorf("page %d starts at %s", page, p.Rows[0].JID())
		}
	}
}

func TestPageCounts(t *testing.T) {
	st, _ := testStore(t)
	got, err := st.PageCounts(context.Background(), []string{saved, stranger, replied, myGroup, otherGrp, "15555550199@s.whatsapp.net"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{saved: 2, stranger: 1, replied: 1, myGroup: 3, otherGrp: 4}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("PageCounts = %v, want %v", got, want)
	}
}

func TestPeopleListWhy(t *testing.T) {
	st, now := testStore(t)
	ctx := context.Background()
	if err := st.SetLabel(ctx, model.Label{JID: stranger, Tier: model.TierSpam, Source: "agent", SetBy: "test-agent", Reason: "prize scam"}); err != nil {
		t.Fatal(err)
	}
	p, err := st.PeopleList(ctx, PeopleQuery{Tab: "all", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	why := map[string]string{}
	for _, r := range p.Rows {
		why[r.JID()] = r.Why
	}
	want := map[string]string{saved: "dm.saved", replied: "dm.replied", oldDM: "dm.saved", stranger: "agent", myGroup: "owner", otherGrp: "group.none"}
	if fmt.Sprint(why) != fmt.Sprint(want) {
		t.Fatalf("why = %v, want %v", why, want)
	}
	for key, n := range map[string]int{"dm.saved": 2, "agent": 1, "owner": 1, "group.none": 1, "dm.none": 0} {
		got, err := st.PeopleList(ctx, PeopleQuery{Tab: "all", Why: key, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		if got.Total != n || len(got.Rows) != n || got.All != 6 {
			t.Errorf("why %s: total %d rows %d all %d, want %d", key, got.Total, len(got.Rows), got.All, n)
		}
	}
}

func TestPrioritySuggestions(t *testing.T) {
	st, now := testStore(t)
	ctx := context.Background()
	// saved (known) gets one message from the owner; replied (real) has two. oldDM is inactive.
	if err := st.AddMessage(ctx, model.Message{ChatJID: saved, WAID: "S1", SenderJID: owner, FromMe: true, Time: now.Add(-time.Hour), Kind: model.KindText}); err != nil {
		t.Fatal(err)
	}
	p, err := st.PeopleList(ctx, PeopleQuery{Tier: model.TierPriority, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range p.Suggest {
		got = append(got, fmt.Sprintf("%s:%d", s.JID(), s.Sent))
	}
	if want := []string{replied + ":2", saved + ":1"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("suggestions = %v, want %v", got, want)
	}
	if p, _ := st.PeopleList(ctx, PeopleQuery{Tab: "active", Now: now}); p.Suggest != nil {
		t.Errorf("suggestions without the priority filter: %v", p.Suggest)
	}
}

func TestApplyTiersAndUndo(t *testing.T) {
	st, _ := testStore(t)
	ctx := context.Background()
	agentLabel := model.Label{JID: stranger, Tier: model.TierSpam, Source: "agent", SetBy: "test-agent", Reason: "prize scam"}
	if err := st.SetLabel(ctx, agentLabel); err != nil {
		t.Fatal(err)
	}
	tierOf := func(jid string) string {
		t.Helper()
		l, err := st.Label(ctx, jid)
		if err != nil {
			t.Fatal(err)
		}
		if l == nil {
			return "auto"
		}
		return l.Tier.String() + "/" + l.SetBy
	}

	byOwner := func(t model.Tier) *model.Label {
		return &model.Label{Tier: t, Source: "owner", SetBy: "owner", Reason: "checked"}
	}
	batch, err := st.ApplyTiers(ctx, []TierChange{
		{JID: saved, Label: byOwner(model.TierPriority)}, // automatic known -> priority
		{JID: stranger, Label: nil},                      // agent spam -> automatic
		{JID: myGroup, Label: byOwner(model.TierReal)},   // owner priority -> real
		{JID: saved, Label: byOwner(model.TierSpam)},     // repeated: ignored
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := tierOf(saved) + " " + tierOf(stranger) + " " + tierOf(myGroup); got != "priority/owner auto real/owner" {
		t.Fatalf("after apply: %s", got)
	}

	// Each audit row has the batch and the previous state.
	log, err := st.AuditLog(ctx, 0, 3)
	if err != nil {
		t.Fatal(err)
	}
	prev := map[string]string{}
	for _, e := range log {
		a, err := ParseTierAudit(e.Detail)
		if err != nil || a.Batch != batch || a.Prev == nil {
			t.Fatalf("audit row %+v: %+v, %v", e, a, err)
		}
		p := a.Prev.Tier.String()
		if a.Prev.Label != nil {
			p += "/" + a.Prev.Label.SetBy
		}
		prev[e.Target] = e.Action + " from " + p
	}
	want := map[string]string{saved: "label from known", stranger: "label.clear from spam/test-agent", myGroup: "label from priority/owner"}
	if fmt.Sprint(prev) != fmt.Sprint(want) {
		t.Fatalf("prev = %v, want %v", prev, want)
	}

	// Undo restores exactly, including the agent's label.
	undo, err := st.UndoBatch(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if got := tierOf(saved) + " " + tierOf(stranger) + " " + tierOf(myGroup); got != "auto spam/test-agent priority/owner" {
		t.Fatalf("after undo: %s", got)
	}
	if l, _ := st.Label(ctx, stranger); l.Reason != agentLabel.Reason || l.Source != "agent" {
		t.Errorf("restored agent label: %+v", l)
	}
	// The undo is a batch too; the original batch can't be undone twice (its chats changed since).
	if _, err := st.UndoBatch(ctx, batch); !errors.Is(err, ErrChanged) {
		t.Errorf("second undo: %v, want ErrChanged", err)
	}
	if _, err := st.UndoBatch(ctx, undo); err != nil {
		t.Fatalf("undo the undo: %v", err)
	}
	if got := tierOf(saved) + " " + tierOf(stranger) + " " + tierOf(myGroup); got != "priority/owner auto real/owner" {
		t.Fatalf("after redo: %s", got)
	}

	// A chat changed since (here by an agent): undo refuses and changes nothing.
	b2, err := st.ApplyTiers(ctx, []TierChange{{JID: replied, Label: byOwner(model.TierKnown)}, {JID: otherGrp, Label: byOwner(model.TierSpam)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLabel(ctx, model.Label{JID: otherGrp, Tier: model.TierUnknown, Source: "agent", SetBy: "test-agent", Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, b2); !errors.Is(err, ErrChanged) {
		t.Fatalf("undo after a change: %v, want ErrChanged", err)
	}
	if got := tierOf(replied) + " " + tierOf(otherGrp); got != "known/owner unknown/test-agent" {
		t.Fatalf("a refused undo changed something: %s", got)
	}
	if _, err := st.UndoBatch(ctx, "nope"); !errors.Is(err, ErrNoBatch) {
		t.Errorf("unknown batch: %v", err)
	}
}

func TestPeopleListTierFilter(t *testing.T) {
	st, now := testStore(t)
	ctx := context.Background()
	all, err := st.PeopleList(ctx, PeopleQuery{Tab: "all", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	want := map[model.Tier]int{model.TierPriority: 1, model.TierKnown: 2, model.TierReal: 1, model.TierUnknown: 2}
	if fmt.Sprint(all.TierCounts) != fmt.Sprint(want) {
		t.Fatalf("tier counts = %v, want %v", all.TierCounts, want)
	}
	known, err := st.PeopleList(ctx, PeopleQuery{Tab: "all", Tier: model.TierKnown, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if got := jids(known.Rows); fmt.Sprint(got) != fmt.Sprint([]string{saved, oldDM}) || known.Total != 2 {
		t.Fatalf("known rows = %v (total %d)", got, known.Total)
	}
	// The counts ignore the tier filter itself (so the other chips still show theirs), but follow the tab.
	if fmt.Sprint(known.TierCounts) != fmt.Sprint(want) {
		t.Errorf("filtered tier counts = %v, want %v", known.TierCounts, want)
	}
	act, err := st.PeopleList(ctx, PeopleQuery{Tier: model.TierKnown, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if got := jids(act.Rows); fmt.Sprint(got) != fmt.Sprint([]string{saved}) || act.TierCounts[model.TierKnown] != 1 {
		t.Errorf("active known rows = %v, counts %v", got, act.TierCounts)
	}
}

func TestInnerRenamedToPriority(t *testing.T) {
	st, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Rows written before the rename.
	if _, err := st.db.Exec(`INSERT INTO labels(jid, tier, source, set_by, reason, set_at) VALUES('120363000000000009@g.us', 'inner', 'owner', 'owner', '', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE agents SET min_tier = 'inner'`); err != nil {
		t.Fatal(err)
	}
	if err := applySchema(st.db); err != nil { // what the next start runs
		t.Fatal(err)
	}
	var n int
	if err := st.db.QueryRow(`SELECT (SELECT count(*) FROM labels WHERE tier = 'inner') + (SELECT count(*) FROM agents WHERE min_tier = 'inner')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("inner rows left after migration: %d (%v)", n, err)
	}
	l, err := st.Label(context.Background(), "120363000000000009@g.us")
	if err != nil || l == nil || l.Tier != model.TierPriority {
		t.Fatalf("label after migration = %+v, %v", l, err)
	}
}
