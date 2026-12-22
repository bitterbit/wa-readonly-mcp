package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/skip2/go-qrcode"
	"golang.org/x/crypto/bcrypt"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
)

// tiers is the ladder, most trusted first, for select boxes.
var tiers = []model.Tier{model.TierPriority, model.TierKnown, model.TierReal, model.TierUnknown, model.TierSpam}

// ---- setup and login ----

func (s *server) setupPage(w http.ResponseWriter, r *http.Request) {
	if s.entryPath(r.Context()) != "/setup" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, "setup.html", map[string]any{"Min": minPassword})
}

func (s *server) setupSubmit(w http.ResponseWriter, r *http.Request) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	ctx := r.Context()
	hash, err := s.d.Store.KV(ctx, passwordKey)
	if err != nil {
		s.fail(w, err)
		return
	}
	if hash != "" {
		http.Error(w, "forbidden: a password is already set", http.StatusForbidden)
		return
	}
	pw, confirm := r.PostFormValue("password"), r.PostFormValue("confirm")
	var msg string
	switch {
	case utf8.RuneCountInString(pw) < minPassword:
		msg = fmt.Sprintf("Use at least %d characters.", minPassword)
	case len(pw) > 72:
		msg = "Use at most 72 bytes (a bcrypt limit)."
	case pw != confirm:
		msg = "The two passwords don't match."
	}
	if msg != "" {
		s.render(w, http.StatusBadRequest, "setup.html", map[string]any{"Min": minPassword, "Error": msg})
		return
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.d.Store.SetKV(ctx, passwordKey, string(b)); err != nil {
		s.fail(w, err)
		return
	}
	s.newSession(w)
	http.Redirect(w, r, "/pair", http.StatusSeeOther)
}

func (s *server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.entryPath(r.Context()) == "/setup" {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, "login.html", nil)
}

func (s *server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	hash, err := s.d.Store.KV(r.Context(), passwordKey)
	if err != nil {
		s.fail(w, err)
		return
	}
	if hash == "" {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(r.PostFormValue("password"))) != nil {
		time.Sleep(failedLoginDelay)
		s.render(w, http.StatusUnauthorized, "login.html", map[string]any{"Error": "Wrong password."})
		return
	}
	s.newSession(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- health and pairing ----

func (s *server) healthPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	seq, err := s.d.Store.LatestSeq(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	data := map[string]any{"Status": s.d.WA.Status(), "Seq": seq, "DataDir": s.dataDir()}
	if h, err := s.d.Events.Health(ctx); err != nil {
		data["HealthErr"] = err.Error()
	} else {
		data["Hooks"] = h
	}
	s.render(w, http.StatusOK, "health.html", data)
}

// dataDir is the folder holding app.db (and wa.db), read from SQLite itself since Deps doesn't carry it.
func (s *server) dataDir() string {
	var seq int
	var name, file string
	if err := s.d.Store.DB().QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &file); err != nil || file == "" {
		return "(unknown: in-memory store)"
	}
	return filepath.Dir(file)
}

func (s *server) pairPage(w http.ResponseWriter, r *http.Request) {
	st := s.d.WA.Status()
	s.render(w, http.StatusOK, "pair.html", map[string]any{"Status": st, "ShowQR": st.NeedsQR && st.QRCode != ""})
}

func (s *server) pairQR(w http.ResponseWriter, r *http.Request) {
	st := s.d.WA.Status()
	if !st.NeedsQR || st.QRCode == "" {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(st.QRCode, qrcode.Medium, 320)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(png)
}

// localPath keeps redirects on this site: only "/path?query" is accepted.
func localPath(p, fallback string) string {
	u, err := url.Parse(p)
	if err != nil || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || u.Host != "" || u.Scheme != "" {
		return fallback
	}
	return p
}

// ---- agents ----

func (s *server) agentsPage(w http.ResponseWriter, r *http.Request) {
	s.renderAgents(w, r, http.StatusOK, nil)
}

func (s *server) renderAgents(w http.ResponseWriter, r *http.Request, status int, data map[string]any) {
	agents, err := s.d.Store.Agents(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["Agents"], data["Tiers"] = agents, tiers
	s.render(w, status, "agents.html", data)
}

func (s *server) createAgent(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	tier, err := model.ParseTier(r.PostFormValue("min_tier"))
	if name == "" || err != nil {
		s.renderAgents(w, r, http.StatusBadRequest, map[string]any{"Error": "Give a name and a min tier."})
		return
	}
	a, token, err := s.d.Store.CreateAgent(r.Context(), name, tier)
	if err != nil {
		s.fail(w, err)
		return
	}
	if r.PostFormValue("can_promote") != "" {
		a.CanPromote = true
		if err := s.d.Store.UpdateAgent(r.Context(), a); err != nil {
			s.fail(w, err)
			return
		}
	}
	// The token is in this response only, never in a URL or the store.
	s.renderAgents(w, r, http.StatusOK, map[string]any{"NewAgent": a, "Token": token})
}

func (s *server) loadAgent(w http.ResponseWriter, r *http.Request) (model.Agent, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return model.Agent{}, false
	}
	a, ok, err := s.d.Store.Agent(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return a, false
	}
	if !ok {
		http.NotFound(w, r)
	}
	return a, ok
}

type chatChoice struct {
	JID, Name string
	Excluded  bool
}

func (s *server) renderAgent(w http.ResponseWriter, r *http.Request, status int, a model.Agent, flash, errMsg string) {
	ctx := r.Context()
	chats, err := s.d.Store.Chats(ctx, 1000, 0)
	if err != nil {
		s.fail(w, err)
		return
	}
	choices := make([]chatChoice, 0, len(chats))
	seen := map[string]bool{}
	for _, c := range chats {
		name := c.Name
		if name == "" {
			if name, err = s.d.Store.DisplayName(ctx, c.JID); err != nil {
				s.fail(w, err)
				return
			}
		}
		seen[c.JID] = true
		choices = append(choices, chatChoice{JID: c.JID, Name: name, Excluded: slices.Contains(a.ExcludedChats, c.JID)})
	}
	for _, jid := range a.ExcludedChats { // excluded chats that are no longer listed stay visible
		if !seen[jid] {
			choices = append(choices, chatChoice{JID: jid, Name: jid, Excluded: true})
		}
	}
	s.render(w, status, "agent.html", map[string]any{
		"Agent": a, "Revoked": !a.RevokedAt.IsZero(), "Chats": choices, "Tiers": tiers, "Flash": flash, "Error": errMsg,
	})
}

func (s *server) agentPage(w http.ResponseWriter, r *http.Request) {
	if a, ok := s.loadAgent(w, r); ok {
		s.renderAgent(w, r, http.StatusOK, a, "", "")
	}
}

func (s *server) updateAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadAgent(w, r)
	if !ok {
		return
	}
	if !a.RevokedAt.IsZero() {
		http.Error(w, "agent is revoked", http.StatusConflict)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tier, err := model.ParseTier(r.PostForm.Get("min_tier"))
	if err != nil {
		s.renderAgent(w, r, http.StatusBadRequest, a, "", err.Error())
		return
	}
	hook := strings.TrimSpace(r.PostForm.Get("webhook_url"))
	if hook != "" {
		u, err := url.Parse(hook)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			s.renderAgent(w, r, http.StatusBadRequest, a, "", "The webhook URL must be an http or https URL.")
			return
		}
	}
	a.MinTier = tier
	a.ExcludedChats = r.PostForm["excluded"]
	a.WebhookURL = hook
	a.CanPromote = r.PostForm.Get("can_promote") != ""
	a.CanPromoteTemp = r.PostForm.Get("can_promote_temp") != ""
	a.WebhookSecret = strings.TrimSpace(r.PostForm.Get("webhook_secret"))
	flash := "Saved."
	if r.PostForm.Get("generate_secret") != "" {
		a.WebhookSecret = randomHex(32)
		flash = "Saved with a new webhook secret. Copy it into the receiving side."
	}
	if err := s.d.Store.UpdateAgent(r.Context(), a); err != nil {
		s.fail(w, err)
		return
	}
	s.renderAgent(w, r, http.StatusOK, a, flash, "")
}

func (s *server) pingAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadAgent(w, r)
	if !ok {
		return
	}
	if !a.RevokedAt.IsZero() || a.WebhookURL == "" {
		s.renderAgent(w, r, http.StatusOK, a, "", "Set a webhook URL first (active agents only).")
		return
	}
	if err := s.d.Events.TestPing(r.Context(), a.ID); err != nil {
		s.renderAgent(w, r, http.StatusOK, a, "", "Test ping failed: "+err.Error())
		return
	}
	s.renderAgent(w, r, http.StatusOK, a, "Test ping delivered.", "")
}

func (s *server) revokeAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadAgent(w, r)
	if !ok {
		return
	}
	if err := s.d.Store.RevokeAgent(r.Context(), a.ID); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/agents", http.StatusSeeOther)
}

// ---- audit ----

const auditPageSize = 50

type auditRow struct {
	model.AuditEntry
	DetailText string
	Tier       *tierLine // label and label.clear rows, as one readable line
}

// tierLine reads "claude-desktop promoted Casey real → known: “reason”". From is "" when the
// row has no prev (agent writes); To is "" for a reset to automatic.
type tierLine struct {
	Actor, Verb, Name, JID, From, To, Reason string
}

func (s *server) auditPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if before < 0 {
		http.Error(w, "bad cursor", http.StatusBadRequest)
		return
	}
	kind := r.URL.Query().Get("kind")
	var actions []string
	if kind == "tiers" {
		actions = []string{model.ActionLabel, model.ActionLabelClear}
	} else {
		kind = ""
	}
	entries, err := s.d.Store.AuditLog(ctx, before, auditPageSize, actions...)
	if err != nil {
		s.fail(w, err)
		return
	}
	rows := make([]auditRow, len(entries))
	for i, e := range entries {
		rows[i] = auditRow{AuditEntry: e, DetailText: string(e.Detail)}
		if e.Action == model.ActionLabel || e.Action == model.ActionLabelClear {
			if rows[i].Tier, err = s.tierLine(ctx, e); err != nil {
				s.fail(w, err)
				return
			}
		}
	}
	data := map[string]any{"Rows": rows, "Kind": kind, "First": before == 0}
	if len(entries) == auditPageSize {
		v := url.Values{"before": {strconv.FormatInt(entries[len(entries)-1].ID, 10)}}
		if kind != "" {
			v.Set("kind", kind)
		}
		data["NextURL"] = "/audit?" + v.Encode()
	}
	s.render(w, http.StatusOK, "audit.html", data)
}

func (s *server) tierLine(ctx context.Context, e model.AuditEntry) (*tierLine, error) {
	a, err := store.ParseTierAudit(e.Detail)
	if err != nil {
		return nil, nil // an unreadable detail shows as raw JSON
	}
	l := &tierLine{Actor: e.Actor, JID: e.Target, Verb: "set"}
	if e.Actor == model.ActorAdmin {
		l.Actor = "you"
	}
	if l.Name, err = s.name(ctx, e.Target); err != nil {
		return nil, err
	}
	if a.Prev != nil {
		l.From = a.Prev.Tier.String()
	}
	if e.Action == model.ActionLabelClear {
		l.Verb = "reset"
		return l, nil
	}
	if a.Label == nil {
		return nil, nil
	}
	l.To, l.Reason = a.Label.Tier.String(), a.Label.Reason
	if a.Label.Source == model.SourceAgent && a.Prev != nil && a.Prev.Tier != a.Label.Tier {
		l.Verb = map[bool]string{true: "promoted", false: "demoted"}[a.Label.Tier > a.Prev.Tier]
	}
	if l.From == l.To {
		l.From = ""
	}
	return l, nil
}
