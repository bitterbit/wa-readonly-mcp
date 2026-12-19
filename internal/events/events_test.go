package events

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/mcp"
	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/replay"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

// Fixture chats (fixtures/synthetic.json) and the tier trust gives them.
const (
	friends  = "120363000000000001@g.us"     // priority (admin label)
	carol    = "15555550103@s.whatsapp.net"  // known DM
	building = "120363000000000002@g.us"     // real group
	spamDM   = "447700900666@s.whatsapp.net" // spam (label)
	vip      = "120363000000000003@g.us"     // unknown group; its only sender is spam
)

// receiver records every delivery it gets.
type receiver struct {
	mu   sync.Mutex
	got  []received
	srv  *httptest.Server
	seen int // deliveries already stamped by the test loop
}

type received struct {
	at        time.Duration // fake time since start, stamped by the test loop
	body      []byte
	timestamp string
	signature string
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.got = append(r.got, received{body: b, timestamp: req.Header.Get("X-Timestamp"), signature: req.Header.Get("X-Signature")})
		r.mu.Unlock()
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func setup(t *testing.T, recvURL, secret string) (*store.Store, model.Agent) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := replay.LoadFile(ctx, "../../fixtures/synthetic.json", st, st); err != nil {
		t.Fatal(err)
	}
	a, _, err := st.CreateAgent(ctx, "hook", model.TierUnknown)
	if err != nil {
		t.Fatal(err)
	}
	a.WebhookURL, a.WebhookSecret = recvURL, secret
	if err := st.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	return st, a
}

// verify is the receiver-side check from the package doc.
func verify(secret, timestamp, signature string, body []byte) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hmac.Equal([]byte("sha256="+hex.EncodeToString(mac.Sum(nil))), []byte(signature))
}

// Acceptance 1 and 3: tier timing on a fake clock, and no spam in any delivery.
func TestBatcherTiming(t *testing.T) {
	ctx := context.Background()
	recv := newReceiver(t)
	st, _ := setup(t, recv.srv.URL, "fixture-secret")
	start := time.Now()
	clock := start
	s := New(mcp.Deps{Store: st, WA: replay.WA{}, Version: "test"}, func() time.Time { return clock }, recv.srv.Client())

	for clock.Sub(start) <= 65*time.Minute {
		if err := s.tick(ctx); err != nil {
			t.Fatal(err)
		}
		recv.mu.Lock()
		for ; recv.seen < len(recv.got); recv.seen++ {
			recv.got[recv.seen].at = clock.Sub(start)
		}
		recv.mu.Unlock()
		clock = clock.Add(5 * time.Second)
	}

	type sighting struct {
		typ string
		at  time.Duration
	}
	seen := map[int64][]sighting{} // message id -> deliveries carrying it
	for _, g := range recv.got {
		if strings.Contains(string(g.body), "SPAMCANARY") {
			t.Errorf("delivery at %v leaks SPAMCANARY: %s", g.at, g.body)
		}
		var d delivery
		if err := json.Unmarshal(g.body, &d); err != nil {
			t.Fatal(err)
		}
		t.Logf("%v: %s, %d messages", g.at, d.Type, len(d.Messages))
		for _, m := range d.Messages {
			seen[m.ID] = append(seen[m.ID], sighting{d.Type, g.at})
		}
	}
	id := func(chat, wa string) int64 {
		m, ok, err := st.MessageByWA(ctx, chat, wa)
		if err != nil || !ok {
			t.Fatalf("fixture %s: %v", wa, err)
		}
		return m.ID
	}
	expect := func(name string, msg int64, typ string, from, to time.Duration) {
		t.Helper()
		got := seen[msg]
		if len(got) != 1 || got[0].typ != typ || got[0].at < from || got[0].at > to {
			t.Errorf("%s: want one %s delivery between %v and %v, got %+v", name, typ, from, to, got)
		}
	}
	expect("priority", id(friends, "FX006"), immediate, 30*time.Second, 60*time.Second)
	expect("known DM", id(carol, "FX101"), batched, 5*time.Minute, 5*time.Minute+10*time.Second)
	expect("real group, no mention", id(building, "FX201"), digest, time.Hour, time.Hour+10*time.Second)
	expect("real group, mention", id(building, "FX205"), batched, 5*time.Minute, 5*time.Minute+10*time.Second)
	for _, f := range []struct{ chat, wa string }{{spamDM, "FX401"}, {building, "FX204"}, {vip, "FX501"}} {
		if got := seen[id(f.chat, f.wa)]; len(got) > 0 {
			t.Errorf("spam fixture %s was sent: %+v", f.wa, got)
		}
	}
	if len(recv.got) == 0 {
		t.Fatal("no deliveries")
	}
}

// Acceptance 2: deliveries are signed; a wrong secret fails verification.
func TestWebhookSigned(t *testing.T) {
	recv := newReceiver(t)
	st, a := setup(t, recv.srv.URL, "fixture-secret")
	s := New(mcp.Deps{Store: st, WA: replay.WA{}, Version: "test"}, nil, recv.srv.Client())
	if err := s.TestPing(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	if len(recv.got) != 1 {
		t.Fatalf("got %d deliveries, want 1", len(recv.got))
	}
	g := recv.got[0]
	if !verify("fixture-secret", g.timestamp, g.signature, g.body) {
		t.Errorf("signature %q doesn't verify", g.signature)
	}
	if verify("wrong-secret", g.timestamp, g.signature, g.body) {
		t.Error("signature verifies with the wrong secret")
	}
	var d delivery
	if err := json.Unmarshal(g.body, &d); err != nil || d.Type != "test" || d.Agent != "hook" {
		t.Errorf("test delivery = %+v, %v", d, err)
	}
}
