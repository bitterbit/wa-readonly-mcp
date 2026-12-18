package store

import (
	"context"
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
	myGroup  = "120363000000000001@g.us"     // created by owner, inner label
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
	must(st.SetLabel(ctx, model.Label{JID: myGroup, Tier: model.TierInner, Source: "owner", SetBy: "owner", Reason: "close friends"}))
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
	if act.All != 6 || act.Active != 5 || act.Inner != 1 {
		t.Fatalf("tab counts: all %d active %d inner %d, want 6 5 1", act.All, act.Active, act.Inner)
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
		myGroup: model.TierInner, otherGrp: model.TierUnknown,
	} {
		if tiers[jid] != want {
			t.Errorf("%s: tier %v, want %v", jid, tiers[jid], want)
		}
	}
	if got := jids(list(PeopleQuery{Tab: "inner"}).Rows); fmt.Sprint(got) != fmt.Sprint([]string{myGroup}) {
		t.Errorf("inner rows = %v", got)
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
