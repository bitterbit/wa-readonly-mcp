package replay_test

import (
	"context"
	"testing"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/replay"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

// The wave 0 gate: fixtures load through model.Sink into SQLite, and edits, deletes,
// search, the outbox and facts come out as the other packages expect.
func TestFixturesLoad(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := replay.LoadFile(ctx, "../../fixtures/synthetic.json", st, st); err != nil {
		t.Fatal(err)
	}
	// Loading twice is a no-op for messages (idempotent sink).
	if err := replay.LoadFile(ctx, "../../fixtures/synthetic.json", st, st); err != nil {
		t.Fatal(err)
	}

	chats, err := st.Chats(ctx, 100, 0)
	if err != nil || len(chats) != 6 {
		t.Fatalf("chats = %d, %v; want 6", len(chats), err)
	}
	if chats[0].JID != "120363000000000001@g.us" {
		t.Errorf("most recent chat = %s; want the Friends group", chats[0].JID)
	}

	edited, ok, _ := st.MessageByWA(ctx, "120363000000000001@g.us", "FX005")
	if !ok || edited.Text != "Running 20 min late" || edited.EditedAt.IsZero() {
		t.Errorf("edit not applied: %+v", edited)
	}
	deleted, ok, _ := st.MessageByWA(ctx, "15555550103@s.whatsapp.net", "FX104")
	if !ok || deleted.Text != "" || deleted.DeletedAt.IsZero() {
		t.Errorf("delete not applied: %+v", deleted)
	}
	voice, _, _ := st.MessageByWA(ctx, "15555550103@s.whatsapp.net", "FX103")
	if voice.Media == nil || !voice.Media.Voice || voice.Media.Seconds != 12 {
		t.Errorf("voice note media = %+v", voice.Media)
	}

	if hits, _ := st.Search(ctx, store.SearchQuery{Query: "ladder", Limit: 10}); len(hits) != 2 {
		t.Errorf("search ladder = %d hits; want 2", len(hits))
	}
	if hits, _ := st.Search(ctx, store.SearchQuery{Query: "10 min", Limit: 10}); len(hits) != 0 {
		t.Errorf("search finds pre-edit text: %d hits", len(hits))
	}
	if hits, _ := st.Search(ctx, store.SearchQuery{Query: `wrong "chat`, Limit: 10}); len(hits) != 0 {
		t.Errorf("search finds deleted text (or failed on a quote): %d hits", len(hits))
	}

	evs, _ := st.EventsAfter(ctx, 0, 100)
	if len(evs) != 22 { // 20 messages + 1 edit + 1 delete
		t.Errorf("outbox events = %d; want 22", len(evs))
	}

	l, _ := st.Label(ctx, "447700900666@s.whatsapp.net")
	if l == nil || l.Tier != model.TierSpam || l.Source != "agent" {
		t.Errorf("spam label = %+v", l)
	}

	carol, _ := st.Facts(ctx, "15555550103@s.whatsapp.net")
	if !carol.Saved || !carol.Replied || carol.Phone != "15555550103" || carol.AdminPhone != "15555550100" {
		t.Errorf("carol facts = %+v", carol)
	}
	frank, _ := st.Facts(ctx, "447700900123@s.whatsapp.net")
	if frank.Saved || frank.Replied || frank.CommonGroups != 0 || frank.FirstMessageText == "" {
		t.Errorf("frank facts = %+v", frank)
	}
	building, _ := st.Facts(ctx, "120363000000000002@g.us")
	if !building.IsGroup || !building.Replied || building.CreatedByMe {
		t.Errorf("building facts = %+v", building)
	}
	if name, _ := st.DisplayName(ctx, "15555550104@s.whatsapp.net"); name != "Dan (apt 7)" {
		t.Errorf("display name = %q", name)
	}
}
