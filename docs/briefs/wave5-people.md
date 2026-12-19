# Wave 5: People & Groups admin redesign, faster /people, Tailwind admin

## Decisions (Gal, 2026-12-18)

- **This design (v4) is approved.** The mockup is [wave5-people-mockup.html](wave5-people-mockup.html). It loads the Tailwind Play CDN, so open it in a browser. The real build uses the standalone CLI (see "Tailwind" below). Names and numbers in the mockup are made up.
- **Tailwind covers the whole admin:** People, the profile page, Health, Pair, Agents, Audit, Login and Setup. One look, one generated `style.css`.
- **No review or approval flow.** Agent changes are already approved by the admin in the agent's own app, and `/audit` is where the admin checks them.
- **Speed first:** the indexes and `PeopleList` land before the UI work. Today `/people` runs one query set per chat (thousands of statements) and renders every chat in a single page of about 1 MB. That takes seconds on the Pi, and longer during backfill.

**Agent vocabulary:** two MCP tools change tiers.
- **`demote`** lowers a tier. Any agent can use it.
- **`promote`** raises a tier. Only agents with **May promote** (`agents.can_promote`) can use it. It is capped at `known` and never overrides a tier the admin set.
- The admin approves promotions in the Duet chat. This UI shows agent changes as a passive hint and doesn't ask for a second approval. Agent actions are audited on `/audit`.

## The stories
1. Pick my inner circle.
2. See at a glance why a chat has its tier.
3. Fix a wrong tier in one click, or many at once.
4. Edit one chat's trust like a profile field.

There is no review or approval flow.

**Key insight:** the 1,000 tiers come from 5 rules, and only about 60 chats are live. The default view is therefore the **Active** chats, and every row says which rule set its tier.

---

## v1 (one implementer, under a day)

### `/people`
- **Tabs:**
  - **Active**, the default: chats active in the last 30 days, newest first.
  - **Inner:** inner chats plus suggestions.
  - **All**, which has a search box.
- **Row** (50 per page):
  - The name, with a muted meta line ("2h" or "212 members · 1h").
  - The **why**, about 6 words, as a link.
  - At most **one ⚠**, with its details in `title`.
  - The **tier pill**, whose `title` gives the tier's meaning.
- **Agent changes** show a muted **↑** or **↓** next to the pill. Its `title` reads, for example, "Promoted by claude-desktop yesterday. Automatic: real." The why line reads `claude-desktop: "their reason"`. Nothing else marks them.
- **One-click fix:** on hover or focus (`group-hover` / `group-focus-within`), the other tiers appear next to the pill.
- **Bulk:** row checkboxes appear on hover. Once any row is checked (`group-has-[:checked]`), one line appears: `N selected · Set to inner known real unknown spam · automatic`.
- **Why link:** clicking a reason opens **All**, filtered to that reason, with a removable chip such as "Not saved, never replied · 200 ×". This is how the admin checks a rule, and how they change many chats by rule (filter, check rows, set).
- **Inner tab suggestions:** known or real chats the admin replied in and that were active in the last 30 days. They're ranked by the admin's own messages in those 30 days ("214 sent · 30d"), and each has a **+ inner** button.

### `/people/{jid}`: a profile
- **Header:**
  - An avatar circle with initials, or the country code for a number.
  - The name.
  - The why line, and a small amber ⚠ line if a warning applies (the first-message link check runs here only).
  - On the right, the **current tier pill**, with its source underneath: `automatic`, `set by you · "reason"` or `set by claude-desktop · "reason"`.
- **Trust section:** a label column on the left ("Trust · What agents may read") and a **vertical radio list** of the five tiers on the right.
  - Each tier has a short meaning:

    | Tier | Meaning |
    |---|---|
    | inner | reads everything, pings now |
    | known | reads everything, pings later |
    | real | reads it as untrusted, digest only |
    | unknown | untrusted, with warnings |
    | spam | sees only that a message came |

  - The current tier is checked and marked "current · automatic" (or "current · set by …").
  - When a label exists, a sixth option appears: **automatic** ("back to the rule: unknown").
  - **Reason and Save appear only once a different tier is picked.** Non-current radios carry a class `alt`, and the reason/Save row is `hidden group-has-[.alt:checked]/trust:flex`. No JavaScript is needed.
  - Save redirects back to the same page with a small **"Saved · Undo"** flash.
- **Details section:** a short `dl` with the WhatsApp name, first seen, groups in common (or the member count for groups), and "visible to claude-desktop". Below it are `<details>` blocks for Messages (last 5), Agent notes and, for groups, Members (the first 50).
- There's no queue walking: no Next button and no Save & next. The "← Active" link returns to the list.

### Behaviour
- **Picking automatic clears the label.** That's also how the admin reverses an agent's change, if they ever want to.
- **Confirmation follows risk:** a confirmation page appears only when a bulk change raises any tier. Single changes apply at once.
- **Undo after every admin change.** `ApplyTiers` writes `prev` and `batch` into each audit row. The flash's Undo calls `UndoBatch`, which restores `prev`. A single change is a batch of one.
- **Why keys** come from `trust.Reason(facts)`, which sits next to `DefaultTier`:

  | Key | Short text |
  |---|---|
  | `dm.saved` | Saved in contacts |
  | `dm.replied` | You replied, not saved |
  | `dm.none` | Not saved, never replied |
  | `group.created` | You created it |
  | `group.posted` | You posted here |
  | `group.none` | You never posted |
  | `admin` | Set by you |
  | `agent` | {agent}: "reason" |

  The why filter on All also accepts `admin` and `agent`.
- **The single ⚠, in priority order** (all of them go in `title`):
  1. Foreign number, not saved, at real or higher.
  2. Name differs from the saved name, at known or higher.
  3. Three or more groups in common, at unknown or lower.

### `/audit`: a small addition
- A **"Tier changes"** filter (`?kind=tiers`) narrows the log to `action IN ('label','label.clear')`.
- These rows render as one readable line:
  - "**claude-desktop** promoted **Casey Sample** real → known: 'colleague, talks daily'"
  - "**you** set **+44 7700 900123** unknown → spam"
  - "**you** reset **Mom** to automatic"
- The before tier comes from `prev`, which admin writes record in v1. Agent writes have no `prev` yet, so those rows show "→ known" until `SetLabel` records it too (see Later).
- Names are resolved with one `DisplayName` lookup per row on a 50-row page, or a single `IN` query.

### Cut in v4
- The whole review concept: the `reviewed` table, `MarkReviewed`, ✓ and "Looks right", "All caught up", queue badges and the "new" dot.
- The agent-change chips, the undo-on-hover affordance (↺), and sorting agent changes first.
- Save & next, and the Next button on the detail page.

### Later
1. History timeline on the profile.
2. `prev` in the MCP `promote`/`demote` path (`SetLabel`), so the Audit page can show the before tier for agent changes.
3. Search over contacts you've never chatted with.
4. Agent read counts.
5. Sort by name.
6. A separate read pool, if the page is still slow during sync.

**Not planned:** JavaScript, approval or review flows, LLM suggestions or scores, charts.

---

## Implementation brief (UX, speed and Tailwind)

### Schema (`IF NOT EXISTS`, no migration step)
```sql
CREATE INDEX IF NOT EXISTS messages_chat_from_me ON messages(chat_jid, ts) WHERE from_me = 1; -- replied + 30-day counts, index-only
CREATE INDEX IF NOT EXISTS chats_activity ON chats(last_activity DESC, jid);
```
No new tables.

### Store (`internal/store/people.go`)

| Function | What it does |
|---|---|
| `PeopleList(ctx, q)` | The perf report's §3 query, without `common_groups`. One statement over all chats, about 3.5 ms on the Mac and an estimated 20–40 ms on the Pi. Tier, why, tab counts, the Active/why filters and the 50-row slice are computed in Go with `trust.DefaultTier`. |
| `PageCounts(ctx, jids)` | One grouped `UNION ALL` statement for the 50 or fewer visible rows: groups in common for DMs, member counts for groups. |
| `AdminMessageCounts(ctx, jids, since)` | One grouped query, Inner tab only. |
| `ApplyTiers(ctx, changes) (batch, err)` | One transaction. Each audit row gets `prev` and `batch`. |
| `UndoBatch(ctx, batch)` | Restores `prev` through `ApplyTiers`. It refuses if a chat has changed since. |
| `AuditLog(ctx, before, limit, actions...)` | The existing function, plus an optional action filter for the Audit page's tier filter. |

The profile page reuses `Facts`, `Label`, `Notes`, `DisplayName` and `Messages(5)`, and adds `GroupMembers(ctx, jid, 50)`. "Visible to" uses `trust.Visible`.

### Admin routes
```
GET  /people?tab=active|inner|all&why=&q=&page=
GET  /people/{jid}
POST /people/tier       (one=… | jid[] + tier; confirm page if a bulk change raises a tier)
POST /people/undo       (batch=…)
GET  /audit?kind=tiers
```
- One form wraps the list. Row buttons are `<button name="one" value="{tier} {jid}">`, which take precedence over the checkboxes.
- The profile Save posts `jid`, `tier` and `reason`, then redirects to `/people/{jid}?batch=…` so the flash can offer Undo.
- Templates: rewrite `people.html`, and add `person.html` and `people_confirm.html`. `audit.html` gains a tier-change row variant and the filter link.

### Tailwind (decided)
- Use the **standalone Tailwind CLI binary**, at a pinned version, so no Node is needed.
- The input is `internal/admin/tailwind.css`, containing `@import "tailwindcss"; @source "./templates";` and little else. Restyle every admin template with utility classes; the old hand-written `style.css` rules go away.
- **`make css`** fetches the pinned binary into `./bin` (sha256-checked) and runs `bin/tailwindcss -i internal/admin/tailwind.css -o internal/admin/static/style.css --minify`.
- **The generated CSS is committed.** Go and Docker builds are unchanged. CI runs `make css && git diff --exit-code`.
- The CSP stays `default-src 'none'; style-src 'self'`. Everything is plain CSS: `group-hover`, `group-focus-within`, `group-has-[:checked]`, `group-has-[.alt:checked]`, `has-[:checked]` and `<details>`. There are no `style=""` attributes and no scripts.

### Speed check
- Target: `/people` and `/people/{jid}` load in **under 300 ms on the Pi**.
- Check after one warm-up: `curl -s -o /dev/null -w '%{time_total}\n' -b 'session=…' http://localhost:8081/people`, run three times.

### Size
About **950 lines**: about 800 for People, the profile and Audit, and about 150 for restyling the other pages.

| Part | Lines |
|---|---|
| Store and schema | ~200 |
| `trust.Reason` and its test | ~50 |
| Admin Go | ~250 |
| Templates | ~190 (Audit included) |
| `tailwind.css` and Makefile | ~40 |
| Restyling Health, Pair, Agents, Login, Setup and the layout | ~150 (templates only) |
| Tests | ~90 |

If time runs short, cut the Inner ranking first (fall back to last activity), then the group Members block.

### v1 checklist
1. [ ] Two indexes.
2. [ ] `PeopleList` (one statement) and `PageCounts` (one grouped statement for 50 or fewer rows).
3. [ ] `trust.Reason`, with a test that it agrees with `DefaultTier`.
4. [ ] `/people`: Active, Inner and All tabs, search, why-link filter, rows (why, ⚠, pill, muted ↑/↓), hover tiers.
5. [ ] Bulk bar via `group-has-[:checked]`, with a confirm page when a bulk change raises a tier.
6. [ ] `ApplyTiers` and `UndoBatch`, with a "Saved · Undo" flash.
7. [ ] Inner suggestions (`AdminMessageCounts`).
8. [ ] Profile page: header with pill and source, Trust radio list (Save appears only on change), Details, `<details>` blocks.
9. [ ] Audit "Tier changes" filter with readable rows.
10. [ ] `make css` with the CSS committed, and CI checks that it is up to date.
11. [ ] Health, Pair, Agents (including the May promote checkbox), Login and Setup restyled with Tailwind.
12. [ ] Pi timing under 300 ms (the lead measures this after deploying).

---

## Change log
- **v1 → v2:**
  - The tier pill became the control.
  - Confirmation now follows risk, with exact undo.
  - Split into v1 and Later; the perf plan merged in.
- **v3, the admin's "too heavy":** moved to Tailwind and cut the sidebar, legends and badges. Took four render passes.
- **v4, admin feedback:**
  - The detail page is now a **profile** with a calm Trust radio list, and Save appears only after a change.
  - **Agent changes need no second approval:** they get a passive ↑/↓ and are audited on `/audit`.
  - **The review concept is gone,** along with the `reviewed` table.
  - Tabs are now Active, Inner and All, with a why-link filter.
  - Took two render passes, and every story was checked on each screenshot.
- **Open, accepted:**
  - Hover-revealed controls are less discoverable. Focus reveals them too, and the profile always works.
  - Bulk changes by rule take two steps: click a why link, then check the rows.

---

## Appendix: `PeopleList` SQL (prototyped on a copy of a real database)

One statement for the whole list. `?` are bound arguments, and the `WHERE` lines are added only for the filters that are set. Measured: a few ms for about 1,000 chats on a laptop, with the two indexes in place.

```sql
SELECT c.jid, c.is_group,
       COALESCE(NULLIF(c.name,''), NULLIF(ct.saved_name,''), NULLIF(ct.business_name,''),
                NULLIF(ct.push_name,''), '')                          AS name,     -- same precedence as today: chat name, then DisplayName
       c.created_by_me, c.muted, c.archived, c.last_activity,
       MIN(c.first_seen, COALESCE(NULLIF(ct.first_seen,0), c.first_seen)) AS first_seen,
       COALESCE(ct.saved_name,'') != ''                               AS saved,
       EXISTS(SELECT 1 FROM messages m WHERE m.chat_jid = c.jid AND m.from_me = 1) AS replied,  -- uses messages_chat_from_me
       l.tier, l.source, l.set_by, l.reason, l.set_at,
       (SELECT COUNT(*) FROM notes n WHERE n.jid = c.jid)              AS note_count
FROM chats c
LEFT JOIN contacts ct ON ct.jid = c.jid
LEFT JOIN labels   l  ON l.jid  = c.jid
WHERE 1=1
  AND c.is_group = ?                                   -- kind
  AND c.last_activity >= ?                             -- Active tab
  AND (lower(c.name) LIKE ?1 OR lower(ct.saved_name) LIKE ?1 OR lower(ct.push_name) LIKE ?1
       OR lower(ct.business_name) LIKE ?1 OR c.jid LIKE ?1)   -- search, '%'||lower(q)||'%'
ORDER BY c.last_activity DESC, c.jid                   -- walks chats_activity
```

- The effective tier is computed in Go with `trust.DefaultTier` (or the label), so the rule lives in one place. The tier, why key, tab counts and why filter are computed over the full result, and then the 50-row slice is taken. That stays cheap up to tens of thousands of chats.
- The fallback from an empty name to the phone number stays in Go, as today.
- Groups in common (DMs) and member counts (groups) are not in this query. `PageCounts` computes them for the visible rows only.
- If it is ever needed, the tier can move into SQL as a `CASE`, with a table test that it agrees with `trust.DefaultTier` on every combination of facts. Not now.
