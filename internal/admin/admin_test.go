package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bitterbit/wa-readonly-mcp/internal/events"
	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

type fakeWA struct{}

func (fakeWA) Status() model.Status { return model.Status{Mode: "replay"} }
func (fakeWA) Download(context.Context, model.MediaRef) ([]byte, error) {
	return nil, nil
}

type fakeEvents struct{}

func (fakeEvents) TestPing(context.Context, int64) error { return nil }
func (fakeEvents) Health(context.Context) (events.Health, error) {
	return events.Health{}, nil
}

const origin = "http://example.com" // httptest.NewRequest's default host

func newHandler(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return Handler(Deps{Store: st, WA: fakeWA{}, Events: fakeEvents{}, Version: "test"}), st
}

func do(h http.Handler, method, path string, form url.Values, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, path, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func setup(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	pw := "correct horse battery"
	w := do(h, "POST", "/setup", url.Values{"password": {pw}, "confirm": {pw}}, map[string]string{"Origin": origin})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("setup: got %d: %s", w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	t.Fatal("setup: no session cookie")
	return nil
}

var (
	pages = []string{"/", "/pair", "/pair/qr.png", "/people", "/people?q=a", "/people/15555550103@s.whatsapp.net", "/agents", "/agents/1", "/audit", "/audit?kind=tiers"}
	posts = []string{"/people/tier", "/people/undo", "/agents", "/agents/1", "/agents/1/ping", "/agents/1/revoke", "/logout"}
)

// 1. Without a session, every page redirects to login or setup, and every POST is refused.
func TestNoSession(t *testing.T) {
	h, st := newHandler(t)
	form := url.Values{"jid": {"15555550103@s.whatsapp.net"}, "tier": {"priority"}, "name": {"x"}, "min_tier": {"known"}}
	check := func(want string) {
		for _, p := range pages {
			w := do(h, "GET", p, nil, nil)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
				t.Errorf("GET %s: got %d -> %q, want redirect to %s", p, w.Code, w.Header().Get("Location"), want)
			}
		}
		for _, p := range posts {
			w := do(h, "POST", p, form, map[string]string{"Origin": origin})
			if w.Code != http.StatusForbidden {
				t.Errorf("POST %s: got %d, want 403", p, w.Code)
			}
		}
		// A made-up cookie is no session either.
		w := do(h, "POST", "/people/tier", form, map[string]string{"Origin": origin}, &http.Cookie{Name: cookieName, Value: "forged"})
		if w.Code != http.StatusForbidden {
			t.Errorf("forged cookie: got %d, want 403", w.Code)
		}
	}
	check("/setup")
	setup(t, h)
	check("/login")
	if l, _ := st.Label(context.Background(), "15555550103@s.whatsapp.net"); l != nil {
		t.Errorf("a refused POST changed a label: %+v", l)
	}
	if as, _ := st.Agents(context.Background()); len(as) != 0 {
		t.Errorf("a refused POST created agents: %+v", as)
	}
}

// 2. A POST with a valid session but a foreign Origin is refused.
func TestForeignOrigin(t *testing.T) {
	h, st := newHandler(t)
	c := setup(t, h)
	form := url.Values{"jid": {"15555550103@s.whatsapp.net"}, "tier": {"priority"}}
	for _, hdr := range []map[string]string{
		{"Origin": "http://evil.example"},
		{"Referer": "http://evil.example/page"},
		{}, // neither header
	} {
		if w := do(h, "POST", "/people/tier", form, hdr, c); w.Code != http.StatusForbidden {
			t.Errorf("%v: got %d, want 403", hdr, w.Code)
		}
	}
	if l, _ := st.Label(context.Background(), "15555550103@s.whatsapp.net"); l != nil {
		t.Fatalf("a cross-origin POST set a label: %+v", l)
	}
	// Same origin works, so the refusals above were the CSRF check.
	if w := do(h, "POST", "/people/tier", form, map[string]string{"Origin": origin}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("same origin: got %d: %s", w.Code, w.Body)
	}
	if l, _ := st.Label(context.Background(), "15555550103@s.whatsapp.net"); l == nil || l.Tier != model.TierPriority || l.SetBy != "admin" {
		t.Fatalf("label after same-origin POST: %+v", l)
	}
}

// 3. Setup works once. A second setup attempt, once a password exists, is refused.
func TestSetupOnce(t *testing.T) {
	h, st := newHandler(t)
	c := setup(t, h)
	hash, _ := st.KV(context.Background(), passwordKey)
	if !strings.HasPrefix(hash, "$2") {
		t.Fatalf("stored hash doesn't look like bcrypt: %q", hash)
	}
	if w := do(h, "GET", "/", nil, nil, c); w.Code != http.StatusOK {
		t.Fatalf("session from setup: GET / got %d", w.Code)
	}
	pw := "another long password"
	w := do(h, "POST", "/setup", url.Values{"password": {pw}, "confirm": {pw}}, map[string]string{"Origin": origin}, c)
	if w.Code != http.StatusForbidden {
		t.Fatalf("second setup: got %d, want 403", w.Code)
	}
	if again, _ := st.KV(context.Background(), passwordKey); again != hash {
		t.Fatal("second setup changed the password hash")
	}
	if w := do(h, "GET", "/setup", nil, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("GET /setup after setup: got %d -> %q", w.Code, w.Header().Get("Location"))
	}
}
