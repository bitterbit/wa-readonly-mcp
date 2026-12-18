package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
	"github.com/bitterbit/wa-readonly-mcp/internal/trust"
)

// The admin People page reads everything here in one statement (PeopleList) plus one small
// grouped statement for the visible rows (PageCounts). No per-chat queries.

const (
	PeoplePageSize = 50
	ActiveWindow   = 30 * 24 * time.Hour // the Active tab and Inner suggestions
)

// PeopleQuery selects rows for the admin People page.
type PeopleQuery struct {
	Tab    string     // "active" (default), "inner" or "all"
	Search string     // case-insensitive substring of a name, or digits of the number
	Why    string     // only rows with this Why key ("" = any)
	Tier   model.Tier // only rows at this effective tier (TierUnset = any)
	Page   int        // 0-based, PeoplePageSize rows each
	Every  bool       // every matching row in Rows, unpaged (bulk "all N matching")
	Now    time.Time  // zero: time.Now()
}

// Person is one chat (a DM or a group) as the People page shows it.
type Person struct {
	Facts        model.Facts // without CommonGroups and FirstMessageText (see PageCounts)
	Name         string      // chat name, saved, business or push name, else the number. Untrusted text.
	BusinessName string
	LastActivity time.Time
	Label        *model.Label // nil: automatic
	NoteCount    int
	Auto         model.Tier // trust.DefaultTier(Facts)
	Tier         model.Tier // effective: the label's tier, else Auto
	Why          string     // trust.Reason key, or trust.ReasonOwner / ReasonAgent when labelled
	Sent         int        // Inner suggestions only: the owner's messages in the ActiveWindow
}

func (p Person) JID() string { return p.Facts.JID }

// People is one page of the People list plus what the tabs need.
type People struct {
	Rows               []Person           // this page
	Total              int                // rows matching the tab, search, why and tier filters, before paging
	TierCounts         map[model.Tier]int // rows per effective tier, matching the tab, search and why (not the tier filter)
	Active, Inner, All int                // tab counts (search and why don't change them)
	Suggest            []Person           // Inner tab only: up to MaxSuggest known or real chats, most messages sent first
}

// MaxSuggest caps the Inner tab's suggestions.
const MaxSuggest = 10

// PeopleList runs one statement over every chat. Tiers, tab counts, filters and the page
// slice are computed in Go, so the tier rule stays in trust.DefaultTier.
func (s *Store) PeopleList(ctx context.Context, q PeopleQuery) (People, error) {
	var out People
	if q.Now.IsZero() {
		q.Now = time.Now()
	}
	owner, err := s.Owner(ctx)
	if err != nil {
		return out, err
	}
	all, err := s.people(ctx, phoneOf(owner))
	if err != nil {
		return out, err
	}
	since := q.Now.Add(-ActiveWindow)
	match := searcher(q.Search)
	out.TierCounts = map[model.Tier]int{}
	var rows, suggest []Person
	for _, p := range all {
		active := !p.LastActivity.Before(since) && !p.LastActivity.IsZero()
		out.All++
		if active {
			out.Active++
		}
		if p.Tier == model.TierInner {
			out.Inner++
		}
		if q.Tab == "inner" && active && p.Facts.Replied && (p.Tier == model.TierKnown || p.Tier == model.TierReal) {
			suggest = append(suggest, p)
		}
		switch q.Tab {
		case "all":
		case "inner":
			if p.Tier != model.TierInner {
				continue
			}
		default:
			if !active {
				continue
			}
		}
		if (match != nil && !match(p)) || (q.Why != "" && p.Why != q.Why) {
			continue
		}
		out.TierCounts[p.Tier]++
		if q.Tier != model.TierUnset && p.Tier != q.Tier {
			continue
		}
		rows = append(rows, p)
	}
	out.Total = len(rows)
	if len(suggest) > 0 {
		if out.Suggest, err = s.rankSuggestions(ctx, suggest, since); err != nil {
			return out, err
		}
	}
	if q.Every {
		out.Rows = rows
		return out, nil
	}
	lo := max(q.Page, 0) * PeoplePageSize
	if lo < len(rows) {
		out.Rows = rows[lo:min(lo+PeoplePageSize, len(rows))]
	}
	return out, nil
}

// people is the one statement: every chat with its facts and label, newest activity first.
func (s *Store) people(ctx context.Context, ownerPhone string) ([]Person, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.jid, c.is_group,
		COALESCE(NULLIF(c.name,''), NULLIF(ct.saved_name,''), NULLIF(ct.business_name,''), NULLIF(ct.push_name,''), ''),
		c.created_by_me, c.muted, c.archived, c.last_activity,
		MIN(c.first_seen, COALESCE(NULLIF(ct.first_seen,0), c.first_seen)),
		COALESCE(ct.saved_name,''), COALESCE(ct.push_name,''), COALESCE(ct.business_name,''),
		EXISTS(SELECT 1 FROM messages m WHERE m.chat_jid = c.jid AND m.from_me = 1),
		l.tier, l.source, l.set_by, l.reason, l.set_at,
		(SELECT COUNT(*) FROM notes n WHERE n.jid = c.jid)
		FROM chats c
		LEFT JOIN contacts ct ON ct.jid = c.jid
		LEFT JOIN labels l ON l.jid = c.jid
		ORDER BY c.last_activity DESC, c.jid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		f := &p.Facts
		var g, cbm, mu, ar, replied int
		var last, first int64
		var lTier, lSource, lSetBy, lReason sql.NullString
		var lAt sql.NullInt64
		if err := rows.Scan(&f.JID, &g, &p.Name, &cbm, &mu, &ar, &last, &first,
			&f.SavedName, &f.PushName, &p.BusinessName, &replied,
			&lTier, &lSource, &lSetBy, &lReason, &lAt, &p.NoteCount); err != nil {
			return nil, err
		}
		f.IsGroup, f.CreatedByMe, f.Muted, f.Archived, f.Replied = g == 1, cbm == 1, mu == 1, ar == 1, replied == 1
		f.FirstSeen, p.LastActivity = fromUnix(first), fromUnix(last)
		if !f.IsGroup {
			f.Phone, f.OwnerPhone = phoneOf(f.JID), ownerPhone
			f.Saved = f.SavedName != ""
		} else {
			f.SavedName, f.PushName = "", ""
		}
		if p.Name == "" {
			p.Name = NumberName(f.JID)
		}
		p.Auto, p.Tier, p.Why = trust.DefaultTier(*f), trust.DefaultTier(*f), trust.Reason(*f)
		if lTier.Valid {
			t, err := model.ParseTier(lTier.String)
			if err != nil {
				return nil, err
			}
			p.Label = &model.Label{JID: f.JID, Tier: t, Source: lSource.String, SetBy: lSetBy.String, Reason: lReason.String, SetAt: fromUnix(lAt.Int64)}
			p.Tier, p.Why = t, trust.ReasonOwner
			if p.Label.Source == "agent" {
				p.Why = trust.ReasonAgent
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// rankSuggestions orders Inner candidates by the owner's messages since, keeping MaxSuggest.
func (s *Store) rankSuggestions(ctx context.Context, cand []Person, since time.Time) ([]Person, error) {
	jids := make([]string, len(cand))
	for i, p := range cand {
		jids[i] = p.JID()
	}
	sent, err := s.OwnerMessageCounts(ctx, jids, since)
	if err != nil {
		return nil, err
	}
	for i := range cand {
		cand[i].Sent = sent[cand[i].JID()]
	}
	slices.SortStableFunc(cand, func(a, b Person) int { return b.Sent - a.Sent }) // ties stay newest first
	return cand[:min(len(cand), MaxSuggest)], nil
}

// OwnerMessageCounts counts the owner's own messages per chat since a time, in one grouped
// statement (index-only on messages_chat_from_me). Chats with none are absent.
func (s *Store) OwnerMessageCounts(ctx context.Context, jids []string, since time.Time) (map[string]int, error) {
	out := map[string]int{}
	if len(jids) == 0 {
		return out, nil
	}
	in, args := inList(jids)
	rows, err := s.db.QueryContext(ctx, `SELECT chat_jid, COUNT(*) FROM messages
		WHERE from_me = 1 AND ts >= ? AND chat_jid IN (`+in+`) GROUP BY chat_jid`, append([]any{since.Unix()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid string
		var n int
		if err := rows.Scan(&jid, &n); err != nil {
			return nil, err
		}
		out[jid] = n
	}
	return out, rows.Err()
}

// Member is one member of a group, with the best name the store has for them ("" if none).
type Member struct{ JID, Name string }

// GroupMembers returns up to limit members of a group, saved contacts first, then by name.
func (s *Store) GroupMembers(ctx context.Context, groupJID string, limit int) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT gm.member_jid,
		COALESCE(NULLIF(ct.saved_name,''), NULLIF(ct.business_name,''), NULLIF(ct.push_name,''), '') AS name
		FROM group_members gm LEFT JOIN contacts ct ON ct.jid = gm.member_jid
		WHERE gm.group_jid = ? ORDER BY COALESCE(ct.saved_name,'') = '', name = '', name, gm.member_jid LIMIT ?`, groupJID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.JID, &m.Name); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// NumberName is the fallback name of a JID with no name: "+15551234567" for a phone JID.
func NumberName(jid string) string {
	if p := phoneOf(jid); p != "" {
		return "+" + p
	}
	return userPart(jid)
}

// searcher returns a filter for the search box, or nil when there is no search.
// It matches any name case-insensitively, and digits typed as "+44 7700-900" against the number.
func searcher(q string) func(Person) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	digits := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9':
			return r
		case r == '+' || r == ' ' || r == '-' || r == '(' || r == ')':
			return -1
		}
		return 'x' // not a number
	}, q)
	return func(p Person) bool {
		for _, s := range []string{p.Name, p.Facts.SavedName, p.Facts.PushName, p.BusinessName, p.Facts.JID} {
			if strings.Contains(strings.ToLower(s), q) {
				return true
			}
		}
		return digits != "" && !strings.Contains(digits, "x") && strings.Contains(userPart(p.Facts.JID), digits)
	}
}

// PageCounts returns, in one grouped statement, groups in common for each person JID and the
// member count for each group JID. JIDs with no rows are absent (zero).
func (s *Store) PageCounts(ctx context.Context, jids []string) (map[string]int, error) {
	out := map[string]int{}
	if len(jids) == 0 {
		return out, nil
	}
	in, args := inList(jids)
	rows, err := s.db.QueryContext(ctx, `SELECT member_jid, COUNT(*) FROM group_members WHERE member_jid IN (`+in+`) GROUP BY member_jid
		UNION ALL
		SELECT group_jid, COUNT(*) FROM group_members WHERE group_jid IN (`+in+`) GROUP BY group_jid`, append(args, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid string
		var n int
		if err := rows.Scan(&jid, &n); err != nil {
			return nil, err
		}
		out[jid] += n
	}
	return out, rows.Err()
}

// inList returns "?,?,?" and the matching arguments.
func inList(vals []string) (string, []any) {
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(vals)), ","), args
}
