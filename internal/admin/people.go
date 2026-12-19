package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/store"
	"github.com/bitterbit/wa-readonly-mcp/internal/trust"
)

// ---- people and groups: the list, one profile, tier changes and undo ----

// tierNames is the ladder as strings, most trusted first.
var tierNames = []string{"priority", "known", "real", "unknown", "spam"}

// whyTexts are the short texts for why keys (trust.Reason, admin and agent).
var whyTexts = map[string]string{
	trust.ReasonSaved:        "Saved in contacts",
	trust.ReasonReplied:      "You replied, not saved",
	trust.ReasonNone:         "Not saved, never replied",
	trust.ReasonGroupCreated: "You created it",
	trust.ReasonGroupPosted:  "You posted here",
	trust.ReasonGroupNone:    "You never posted",
	trust.ReasonAdmin:        "Set by you",
	trust.ReasonAgent:        "Set by an agent",
}

// whyLine is a row's why: the rule's text, or `agent: "reason"` for an agent's label.
func whyLine(why string, l *model.Label) string {
	if why == trust.ReasonAgent && l != nil {
		if l.Reason == "" {
			return l.SetBy
		}
		return l.SetBy + ": “" + l.Reason + "”"
	}
	return whyTexts[why]
}

// listRow is one row of the People list (or a priority suggestion). Names are untrusted text.
type listRow struct {
	JID, Name, Meta   string
	Why, WhyKey       string
	Warn              string // every warning, joined; "" for none
	Tier              string
	Others            []string // the tiers the hover buttons offer
	Arrow, ArrowTitle string   // an agent's change: ↑ or ↓, with who and when
	Sent              int
	Checked           bool // "Select all" ticked every row on the page
}

func makeRow(p store.Person, counts map[string]int) listRow {
	f := p.Facts
	r := listRow{JID: f.JID, Name: p.Name, Meta: ago(p.LastActivity), WhyKey: p.Why, Why: whyLine(p.Why, p.Label), Tier: p.Tier.String(), Sent: p.Sent}
	if f.IsGroup {
		n := counts[f.JID]
		r.Meta = strings.TrimSuffix(fmt.Sprintf("%s member%s · %s", num(n), map[bool]string{true: "s"}[n != 1], r.Meta), " · ")
	} else {
		f.CommonGroups = counts[f.JID]
	}
	r.Warn = strings.Join(trust.Warnings(f, p.Tier), " · ")
	for _, t := range tierNames {
		if t != r.Tier {
			r.Others = append(r.Others, t)
		}
	}
	if l := p.Label; l != nil && l.Source == model.SourceAgent && l.Tier != p.Auto {
		verb := "Promoted"
		r.Arrow = "↑"
		if l.Tier < p.Auto {
			verb, r.Arrow = "Demoted", "↓"
		}
		r.ArrowTitle = fmt.Sprintf("%s by %s %s. Automatic: %s.", verb, l.SetBy, days(l.SetAt), p.Auto)
	}
	return r
}

// listFilter reads the list's tab, why, search and tier filter from a query or a form.
func listFilter(v url.Values) (tab, why, q string, tier model.Tier) {
	tab, why, q = v.Get("tab"), strings.TrimSpace(v.Get("why")), strings.TrimSpace(v.Get("q"))
	if _, ok := whyTexts[why]; !ok {
		why = ""
	}
	if t, err := model.ParseTier(v.Get("tier")); err == nil {
		tier = t // unset: any
	}
	if tab == "inner" { // the old Inner tab: every priority chat
		tab, tier = "all", model.TierPriority
	}
	switch {
	case tab == "active" || tab == "all":
	case why != "" || q != "":
		tab = "all"
	default:
		tab = "active"
	}
	return tab, why, q, tier
}

func (s *server) peoplePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	qv := r.URL.Query()
	tab, why, q, tier := listFilter(qv)
	selAll := qv.Get("sel") == "all"
	page, _ := strconv.Atoi(qv.Get("page"))
	page = max(page, 1)
	list, err := s.d.Store.PeopleList(ctx, store.PeopleQuery{Tab: tab, Search: q, Why: why, Tier: tier, Page: page - 1})
	if err != nil {
		s.fail(w, err)
		return
	}
	var jids []string
	for _, p := range append(list.Rows, list.Suggest...) {
		jids = append(jids, p.JID())
	}
	counts, err := s.d.Store.PageCounts(ctx, jids)
	if err != nil {
		s.fail(w, err)
		return
	}
	rows, suggest := make([]listRow, len(list.Rows)), make([]listRow, len(list.Suggest))
	for i, p := range list.Rows {
		rows[i] = makeRow(p, counts)
		rows[i].Checked = selAll
	}
	for i, p := range list.Suggest {
		suggest[i] = makeRow(p, counts)
	}
	tierName := ""
	if tier != model.TierUnset {
		tierName = tier.String()
	}
	agents, err := s.d.Store.Agents(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Tier chips: each tier's count under the current tab, search and why; a click filters to
	// that tier, and clicking the chosen one again clears the filter.
	var chips []tierChip
	for _, name := range tierNames {
		t, _ := model.ParseTier(name)
		c := tierChip{Name: name, Count: num(list.TierCounts[t]), On: name == tierName}
		c.Who, c.What, c.Read = access(agents, "", t)
		c.URL = peopleURL(tab, why, q, name, 1)
		if c.On {
			c.URL = peopleURL(tab, why, q, "", 1)
		}
		chips = append(chips, c)
	}
	data := s.flash(r, map[string]any{
		"Tab": tab, "Q": q, "Why": why, "WhyText": whyTexts[why], "Total": list.Total,
		"Rows": rows, "Suggest": suggest, "Tiers": tierNames, "TierFilter": tierName, "TierChips": chips,
		"Active": num(list.Active), "All": num(list.All),
		"ClearWhyURL": peopleURL("all", "", q, tierName, 1), "ClearQURL": peopleURL("all", why, "", tierName, 1),
		"SelAll": selAll, "TotalNum": num(list.Total), "MoreThanPage": list.Total > len(rows),
		"FilterTab": tab, "FilterWhy": why, "FilterQ": q,
	})
	// "Select all" is this page's URL with sel=all; "Clear selection" is it without.
	sel := *r.URL
	sv := withoutFlash(sel.Query())
	if selAll {
		sv.Del("sel")
	} else {
		sv.Set("sel", "all")
	}
	sel.RawQuery = sv.Encode()
	data["SelURL"] = sel.RequestURI()
	// "Clear" in the bulk bar reloads the page with nothing ticked.
	sv.Del("sel")
	sel.RawQuery = sv.Encode()
	data["ClearSelURL"] = sel.RequestURI()
	if page > 1 {
		data["PrevURL"] = peopleURL(tab, why, q, tierName, page-1)
	}
	if page*store.PeoplePageSize < list.Total {
		data["NextURL"] = peopleURL(tab, why, q, tierName, page+1)
	}
	s.render(w, http.StatusOK, "people.html", data)
}

// tierGets is what an agent that reads a tier gets; tierFor is who the tier is for.
var (
	tierGets = map[model.Tier]string{
		model.TierPriority: "everything, pings now",
		model.TierKnown:    "everything, pings later",
		model.TierReal:     "as untrusted, pings hourly",
		model.TierUnknown:  "as untrusted, with warnings",
		model.TierSpam:     "who and when, no pings",
	}
	tierFor = map[model.Tier]string{
		model.TierPriority: "people closest to you",
		model.TierKnown:    "people you know",
		model.TierReal:     "people you don't know well",
		model.TierUnknown:  "new, not sorted yet",
		model.TierSpam:     "hidden in groups too",
	}
)

// readers names the agents that see a chat at tier t, and counts the agents that aren't revoked.
// An empty jid asks about the tier in general, without any agent's excluded chats.
func readers(agents []model.Agent, jid string, t model.Tier) (names []string, active int) {
	for _, a := range agents {
		if !a.RevokedAt.IsZero() {
			continue
		}
		active++
		if trust.Visible(a, jid, t) {
			names = append(names, a.Name)
		}
	}
	return names, active
}

// joinReaders is "Ana", "Ana, Bo" (joined by sep), "all 3 agents" or "3 of 4 agents".
func joinReaders(names []string, active int, sep string) string {
	switch {
	case len(names) <= 2:
		return strings.Join(names, sep)
	case len(names) == active:
		return fmt.Sprintf("all %d agents", active)
	}
	return fmt.Sprintf("%d of %d agents", len(names), active)
}

// access is the two lines shown for a tier: who reads it, then what they get, or who the tier
// is for if no agent reads it. read is false if none does.
func access(agents []model.Agent, jid string, t model.Tier) (who, what string, read bool) {
	names, active := readers(agents, jid, t)
	switch {
	case active == 0:
		return "No agents yet", tierGets[t], false
	case len(names) == 0:
		return "No agent reads this", tierFor[t], false
	case t == model.TierSpam:
		return "Seen by " + joinReaders(names, active, ", "), tierGets[t], true
	}
	return "Read by " + joinReaders(names, active, ", "), tierGets[t], true
}

// raiseEffect says who will read chats raised to tier t, for the confirmation page.
func raiseEffect(agents []model.Agent, t model.Tier) string {
	names, active := readers(agents, "", t)
	if len(names) == 0 {
		return "No agent will read these chats."
	}
	who := joinReaders(names, active, " and ")
	if len(names) > 2 { // "all 3 agents" starts the sentence
		who = strings.ToUpper(who[:1]) + who[1:]
	}
	if t >= model.TierKnown {
		return who + " will read everything in these chats."
	}
	return who + " will read these chats as untrusted."
}

// tierChip is one tier in the filter row above the list.
type tierChip struct {
	Name, Count, URL string
	Who, What        string // see access
	On, Read         bool
}

func peopleURL(tab, why, q, tier string, page int) string {
	v := url.Values{"tab": {tab}}
	if why != "" {
		v.Set("why", why)
	}
	if q != "" {
		v.Set("q", q)
	}
	if tier != "" {
		v.Set("tier", tier)
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	return "/people?" + v.Encode()
}

// flash adds the "Saved · Undo" state from the URL (set by setTier and undo) and Back, this
// page's own URL without it.
func (s *server) flash(r *http.Request, data map[string]any) map[string]any {
	qv := r.URL.Query()
	if b := qv.Get("batch"); len(b) == 16 && strings.Trim(b, "0123456789abcdef") == "" {
		data["Batch"] = b
	}
	data["Undone"] = qv.Get("undone") == "1"
	if n, err := strconv.Atoi(qv.Get("same")); err == nil && n > 0 {
		data["Same"] = n
		if to := qv.Get("to"); to == "automatic" || slices.Contains(tierNames, to) {
			data["SameTo"] = to
		}
	}
	data["UndoFailed"] = qv.Get("undo") == "changed"
	u := *r.URL
	u.RawQuery = withoutFlash(qv).Encode()
	data["Back"] = u.RequestURI()
	return data
}

func withoutFlash(v url.Values) url.Values {
	v.Del("batch")
	v.Del("undone")
	v.Del("undo")
	v.Del("same")
	v.Del("to")
	return v
}

// withParam returns the local path p with the key-value pairs kv set and any earlier flash removed.
func withParam(p string, kv ...string) string {
	u, err := url.Parse(p)
	if err != nil {
		return p
	}
	q := withoutFlash(u.Query())
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	u.RawQuery = q.Encode()
	return u.RequestURI()
}

// raise is one chat a bulk change would move to a more trusted tier.
type raise struct{ Name, From, To string }

// setTier applies a tier change from the list (a row button "one", or checked rows plus a
// bulk "tier" button) or from a profile (jid, tier, reason). A bulk change that raises any
// tier shows a confirmation page first; everything else applies at once.
func (s *server) setTier(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	back := localPath(f.Get("back"), "/people")
	name, jids := f.Get("tier"), f["jid"]
	if one := f.Get("one"); one != "" { // a row's own button wins over the checkboxes
		var jid string
		name, jid, _ = strings.Cut(one, " ")
		jids = []string{jid}
	}
	var target model.Tier // unset: automatic
	if name != "automatic" && name != "default" {
		t, err := model.ParseTier(name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		target = t
	}
	var clean []string
	seen := map[string]bool{}
	for _, j := range jids {
		if j = strings.TrimSpace(j); j != "" && !seen[j] {
			seen[j] = true
			clean = append(clean, j)
		}
	}
	if f.Get("every") == "1" && f.Get("one") == "" { // "all N matching": the list's filter, every page
		// The bulk buttons post "tier", so the list's own tier filter comes as "tier_filter".
		tab, why, q, tier := listFilter(url.Values{"tab": f["tab"], "why": f["why"], "q": f["q"], "tier": f["tier_filter"]})
		list, err := s.d.Store.PeopleList(ctx, store.PeopleQuery{Tab: tab, Search: q, Why: why, Tier: tier, Every: true})
		if err != nil {
			s.fail(w, err)
			return
		}
		clean = clean[:0]
		for _, p := range list.Rows {
			clean = append(clean, p.JID())
		}
	}
	if len(clean) == 0 {
		http.Error(w, "pick at least one chat", http.StatusBadRequest)
		return
	}
	// Skip chats the change wouldn't move: already at that tier, or already automatic.
	clean, same, err := s.withoutNoOps(ctx, clean, target)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(clean) == 0 {
		http.Redirect(w, r, withParam(back, "same", strconv.Itoa(same), "to", name), http.StatusSeeOther)
		return
	}
	if len(clean) > 1 && f.Get("confirm") == "" {
		raises, err := s.raises(ctx, clean, target)
		if err != nil {
			s.fail(w, err)
			return
		}
		if len(raises) > 0 {
			effect := "Agents may read more from these chats."
			if target != model.TierUnset {
				agents, err := s.d.Store.Agents(ctx)
				if err != nil {
					s.fail(w, err)
					return
				}
				effect = raiseEffect(agents, target)
			}
			s.render(w, http.StatusOK, "people_confirm.html", map[string]any{
				"Raises": raises, "JIDs": clean, "Tier": name, "Back": back, "Effect": effect,
			})
			return
		}
	}
	reason := strings.TrimSpace(f.Get("reason"))
	if utf8.RuneCountInString(reason) > 200 {
		reason = string([]rune(reason)[:200])
	}
	changes := make([]store.TierChange, len(clean))
	for i, j := range clean {
		changes[i].JID = j
		if target != model.TierUnset {
			changes[i].Label = &model.Label{Tier: target, Source: model.SourceAdmin, SetBy: model.ActorAdmin, Reason: reason}
		}
	}
	batch, err := s.d.Store.ApplyTiers(ctx, changes)
	if err != nil {
		s.fail(w, err)
		return
	}
	kv := []string{"batch", batch}
	if same > 0 {
		kv = append(kv, "same", strconv.Itoa(same), "to", name)
	}
	http.Redirect(w, r, withParam(back, kv...), http.StatusSeeOther)
}

// withoutNoOps drops the chats a change to target (unset: automatic) would leave as they are,
// and returns how many it dropped. Setting a chat's current tier again is a no-op, even if
// that tier is automatic today: pinning it adds nothing the admin can see.
func (s *server) withoutNoOps(ctx context.Context, jids []string, target model.Tier) ([]string, int, error) {
	var keep []string
	for _, j := range jids {
		l, err := s.d.Store.Label(ctx, j)
		if err != nil {
			return nil, 0, err
		}
		cur := model.TierUnset
		switch {
		case target == model.TierUnset: // automatic: a no-op only if there's no label
		case l != nil:
			cur = l.Tier
		default:
			f, err := s.d.Store.Facts(ctx, j)
			if err != nil {
				return nil, 0, err
			}
			cur = trust.DefaultTier(f)
		}
		if (target == model.TierUnset && l == nil) || (target != model.TierUnset && cur == target) {
			continue
		}
		keep = append(keep, j)
	}
	return keep, len(jids) - len(keep), nil
}

// raises lists the chats whose effective tier the change would raise (target unset: automatic).
func (s *server) raises(ctx context.Context, jids []string, target model.Tier) ([]raise, error) {
	res := trust.Resolver{L: s.d.Store}
	var out []raise
	for _, j := range jids {
		cur, err := res.Tier(ctx, j)
		if err != nil {
			return nil, err
		}
		to := target
		if to == model.TierUnset {
			f, err := s.d.Store.Facts(ctx, j)
			if err != nil {
				return nil, err
			}
			to = trust.DefaultTier(f)
		}
		if to > cur {
			name, err := s.name(ctx, j)
			if err != nil {
				return nil, err
			}
			out = append(out, raise{Name: name, From: cur.String(), To: to.String()})
		}
	}
	return out, nil
}

// name is the People page's name for a JID: the chat's name, else DisplayName, else "+number".
func (s *server) name(ctx context.Context, jid string) (string, error) {
	c, ok, err := s.d.Store.Chat(ctx, jid)
	if err != nil || (ok && c.Name != "") {
		return c.Name, err
	}
	n, err := s.d.Store.DisplayName(ctx, jid)
	if err == nil && "+"+n == store.NumberName(jid) {
		n = "+" + n
	}
	return n, err
}

func (s *server) undoTiers(w http.ResponseWriter, r *http.Request) {
	back := localPath(r.PostFormValue("back"), "/people")
	_, err := s.d.Store.UndoBatch(r.Context(), r.PostFormValue("batch"))
	switch {
	case errors.Is(err, store.ErrChanged), errors.Is(err, store.ErrNoBatch):
		http.Redirect(w, r, withParam(back, "undo", "changed"), http.StatusSeeOther)
	case err != nil:
		s.fail(w, err)
	default:
		http.Redirect(w, r, withParam(back, "undone", "1"), http.StatusSeeOther)
	}
}

// ---- one profile ----

type trustOption struct {
	Value, Meaning string
	Current        bool
}

type messageLine struct{ When, Who, Text string }

func (s *server) personPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	jid := r.PathValue("jid") // any JID: group members may have no chat or contact row yet
	if !strings.Contains(jid, "@") {
		http.NotFound(w, r)
		return
	}
	f, err := s.d.Store.Facts(ctx, jid)
	if err != nil {
		s.fail(w, err)
		return
	}
	label, err := s.d.Store.Label(ctx, jid)
	if err != nil {
		s.fail(w, err)
		return
	}
	name, err := s.name(ctx, jid)
	if err != nil {
		s.fail(w, err)
		return
	}
	auto, why := trust.DefaultTier(f), trust.Reason(f)
	tier, source := auto, "automatic"
	if label != nil {
		tier, why, source = label.Tier, trust.ReasonAdmin, "set by you"
		if label.Source == model.SourceAgent {
			why, source = trust.ReasonAgent, "set by "+label.SetBy
		}
	}
	agents, err := s.d.Store.Agents(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	var opts []trustOption
	for _, name := range tierNames {
		t, _ := model.ParseTier(name)
		who, what, _ := access(agents, jid, t)
		opts = append(opts, trustOption{Value: name, Meaning: who + " · " + what, Current: t == tier})
	}
	if label != nil {
		opts = append(opts, trustOption{Value: "automatic", Meaning: "back to the rule: " + auto.String()})
	}

	data := map[string]any{
		"JID": jid, "Name": name, "Avatar": avatar(name, f.Phone), "IsGroup": f.IsGroup,
		"Why": whyLine(why, label), "Warn": strings.Join(trust.Warnings(f, tier), " · "),
		"Tier": tier.String(), "Source": source, "Label": label, "Options": opts,
		"PushName": f.PushName, "FirstSeen": days(f.FirstSeen), "CommonGroups": f.CommonGroups,
	}
	if f.IsGroup {
		counts, err := s.d.Store.PageCounts(ctx, []string{jid})
		if err != nil {
			s.fail(w, err)
			return
		}
		members, err := s.d.Store.GroupMembers(ctx, jid, 50)
		if err != nil {
			s.fail(w, err)
			return
		}
		for i := range members {
			if members[i].Name == "" {
				members[i].Name = store.NumberName(members[i].JID)
			}
		}
		data["MemberCount"], data["Members"] = counts[jid], members
	}
	visible, _ := readers(agents, jid, tier)
	data["VisibleTo"] = strings.Join(visible, ", ")
	msgs, err := s.d.Store.Messages(ctx, store.MessagesQuery{Chat: jid, Limit: 5})
	if err != nil {
		s.fail(w, err)
		return
	}
	lines := make([]messageLine, len(msgs))
	for i, m := range msgs {
		l := messageLine{When: ago(m.Time), Who: "you", Text: m.Text}
		if !m.FromMe {
			if l.Who, err = s.name(ctx, m.SenderJID); err != nil {
				s.fail(w, err)
				return
			}
		}
		switch {
		case !m.DeletedAt.IsZero():
			l.Text = "(deleted)"
		case m.Kind != model.KindText:
			l.Text = strings.TrimSpace("[" + string(m.Kind) + "] " + m.Text)
		}
		lines[len(msgs)-1-i] = l // oldest first, like a chat
	}
	data["Messages"] = lines
	if data["Notes"], err = s.d.Store.Notes(ctx, jid); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, http.StatusOK, "person.html", s.flash(r, data))
}

// avatar is what the profile's circle shows: "+44" for a bare number, else up to two initials.
func avatar(name, phone string) string {
	if strings.HasPrefix(name, "+") && phone != "" {
		if cc := trust.CountryCode(phone); cc != "" {
			return "+" + cc
		}
		return "#"
	}
	var out []rune
	for _, w := range strings.Fields(name) {
		r, _ := utf8.DecodeRuneInString(w)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToUpper(r))
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return string(out)
}

// ---- small formatting helpers ----

// ago is a short age: "now", "5m", "2h", "3d", "4mo", "2y"; "" for the zero time.
func ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d.Hours()/24/30))
	}
	return fmt.Sprintf("%dy", int(d.Hours()/24/365))
}

// days is a calendar age: "today", "yesterday", "5 days ago"; "unknown" for the zero time.
func days(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	y1, m1, d1 := time.Now().Date()
	y2, m2, d2 := t.Local().Date()
	switch n := int(time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC).Sub(time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC)).Hours() / 24); {
	case n <= 0:
		return "today"
	case n == 1:
		return "yesterday"
	default:
		return fmt.Sprintf("%d days ago", n)
	}
}

// num formats a count with thousands separators: 1,000.
func num(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
