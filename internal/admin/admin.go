// Package admin is the owner's local web UI: pairing QR, health, tiers, agents and tokens,
// webhooks and the audit log. It is never exposed through the tunnel.
//
// CONTRACT: Deps and Handler are fixed by the lead.
package admin

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/events"
	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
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

//go:embed templates/*.html static/style.css
var files embed.FS

const (
	passwordKey      = "admin_password_hash"
	cookieName       = "wa_admin_session"
	sessionTTL       = 12 * time.Hour
	minPassword      = 12
	failedLoginDelay = time.Second
)

type server struct {
	d     Deps
	pages map[string]*template.Template

	mu       sync.Mutex
	sessions map[string]time.Time // token -> expiry; in memory, so a restart logs you out
	setupMu  sync.Mutex           // serializes first-run setup
}

// Handler serves the admin UI. The owner sets a password on first visit (stored hashed in kv).
func Handler(d Deps) http.Handler {
	s := &server{d: d, pages: parsePages(), sessions: map[string]time.Time{}}

	open := http.NewServeMux() // reachable without a session
	open.HandleFunc("GET /setup", s.setupPage)
	open.HandleFunc("POST /setup", s.sameOrigin(s.setupSubmit))
	open.HandleFunc("GET /login", s.loginPage)
	open.HandleFunc("POST /login", s.sameOrigin(s.loginSubmit))
	open.HandleFunc("GET /style.css", serveCSS)
	// Liveness for the container healthcheck: no data, no session needed.
	open.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })

	authed := http.NewServeMux()
	authed.HandleFunc("GET /{$}", s.healthPage)
	authed.HandleFunc("GET /pair", s.pairPage)
	authed.HandleFunc("GET /pair/qr.png", s.pairQR)
	authed.HandleFunc("GET /people", s.peoplePage)
	authed.HandleFunc("GET /people/{jid}", s.personPage)
	authed.HandleFunc("POST /people/tier", s.setTier)
	authed.HandleFunc("POST /people/undo", s.undoTiers)
	authed.HandleFunc("GET /agents", s.agentsPage)
	authed.HandleFunc("POST /agents", s.createAgent)
	authed.HandleFunc("GET /agents/{id}", s.agentPage)
	authed.HandleFunc("POST /agents/{id}", s.updateAgent)
	authed.HandleFunc("POST /agents/{id}/ping", s.pingAgent)
	authed.HandleFunc("POST /agents/{id}/revoke", s.revokeAgent)
	authed.HandleFunc("GET /audit", s.auditPage)
	authed.HandleFunc("POST /logout", s.logout)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

		if hnd, pattern := open.Handler(r); pattern != "" {
			hnd.ServeHTTP(w, r)
			return
		}
		if !s.validSession(r) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "forbidden: log in first", http.StatusForbidden)
				return
			}
			http.Redirect(w, r, s.entryPath(r.Context()), http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !originOK(r) {
			http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
			return
		}
		authed.ServeHTTP(w, r)
	})
}

// ---- pages and templates ----

func parsePages() map[string]*template.Template {
	funcs := template.FuncMap{"when": when, "meaning": meaning}
	names, err := fs.Glob(files, "templates/*.html")
	if err != nil {
		panic(err)
	}
	pages := map[string]*template.Template{}
	for _, n := range names {
		base := n[len("templates/"):]
		if base == "layout.html" {
			continue
		}
		pages[base] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", n))
	}
	return pages
}

// navOf is the header link each page highlights.
var navOf = map[string]string{
	"health.html": "health", "pair.html": "pair", "agents.html": "agents", "agent.html": "agents", "audit.html": "audit",
	"people.html": "people", "person.html": "people", "people_confirm.html": "people",
}

// meaning is what a tier lets agents do, for pill titles and the profile's Trust list.
func meaning(tier string) string {
	return map[string]string{
		"priority": "reads everything, pings now",
		"known":    "reads everything, pings later",
		"real":     "reads it as untrusted, digest only",
		"unknown":  "untrusted, with warnings",
		"spam":     "sees only that a message came",
	}[tier]
}

func when(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// render writes a page. Data is plain values: html/template escapes every one of them.
func (s *server) render(w http.ResponseWriter, status int, page string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["Version"] = s.d.Version
	data["Public"] = page == "setup.html" || page == "login.html"
	data["Nav"] = navOf[page]
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].Execute(w, data); err != nil {
		slog.Error("admin: render", "page", page, "err", err)
	}
}

func (s *server) fail(w http.ResponseWriter, err error) {
	slog.Error("admin", "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func serveCSS(w http.ResponseWriter, r *http.Request) {
	b, _ := files.ReadFile("static/style.css")
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Write(b)
}

// ---- sessions and CSRF ----

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *server) newSession(w http.ResponseWriter) {
	tok := randomHex(32)
	s.mu.Lock()
	s.sessions[tok] = time.Now().Add(sessionTTL)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

func (s *server) validSession(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.sessions[c.Value]
	if ok && time.Now().After(exp) {
		delete(s.sessions, c.Value)
		return false
	}
	return ok
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// originOK is the CSRF check: the Origin (or, failing that, the Referer) must be this host.
func originOK(r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	if src == "" || src == "null" {
		return false
	}
	u, err := url.Parse(src)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host == r.Host
}

func (s *server) sameOrigin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !originOK(r) {
			http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// entryPath is where a visitor without a session goes: setup on first run, else login.
func (s *server) entryPath(ctx context.Context) string {
	hash, err := s.d.Store.KV(ctx, passwordKey)
	if err == nil && hash == "" {
		return "/setup"
	}
	return "/login"
}
