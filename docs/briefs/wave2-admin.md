# Brief: admin (wave 2)

You implement `internal/admin`, the owner's small local web UI on `:8081`. It is never exposed through the tunnel. It's how the owner pairs, sees health, sets trust tiers in either direction, manages agents and webhooks, and reads the audit log.

## You own

- `internal/admin/**` (code, embedded templates and CSS, tests). Nothing else.
- **Don't edit** model, store, trust, mcp, events, wa, replay, fixtures, cmd or scripts. If the contract blocks you, stop and say exactly what you need.

## Read first

- `internal/admin/admin.go`: stubs; keep `Deps`, `Events` and `Handler`
- `internal/model/model.go`
- `internal/store/*.go`:
  - `Chats`, `Contact`, `SearchContacts`, `Facts`, `Label`, `Labels`, `SetLabel`, `ClearLabel`, `Notes`, `AddNote`
  - agents: `CreateAgent`, `Agents`, `Agent`, `UpdateAgent`, `RevokeAgent`
  - `AuditLog`, `KV`, `SetKV`, `LatestSeq`, `DisplayName`
- `internal/trust/trust.go`: `Resolver`, `DefaultTier`, `Signals`
- `internal/events/events.go`: `TestPing`, `Health`
- PLAN.md sections "Admin UI", "Trust tiers", "Who can change tiers" and "Agent access"

## What to build

Server-rendered `html/template` pages, embedded with `embed`, one small CSS file, no JS framework. Keep it plain and readable. The pages:

- **Setup and login.**
  - First visit with no `admin_password_hash` in kv: set a password (at least 12 characters), stored as a bcrypt hash (`golang.org/x/crypto/bcrypt`).
  - After that, a login form. A failed login waits about 1 s.
  - Session: a random cookie, `HttpOnly`, `SameSite=Strict`, kept in memory, expiring after 12 h. A restart logs you out.
  - Every POST requires a valid session and an `Origin`/`Referer` matching the request host (CSRF).
- **Pair.**
  - Shows `WA.Status()`: connected, needs QR, mode.
  - When `NeedsQR` and `QRCode` is set: the QR code as a PNG via `github.com/skip2/go-qrcode` (already in go.mod), on a page that refreshes every 5 s.
  - Unlinking happens from the phone (say so); no unlink button in v1.
- **Health.**
  - status, last message time, newest outbox seq
  - from `Events.Health`: pending and dropped webhooks, last sent
  - where the data lives and the warning: "wa.db is your WhatsApp session; anyone with it can act as you"
- **People and groups.**
  - Chats, most recent first, filterable by tier.
  - Each row shows: name, JID, effective tier, whether it's the default or a label (and who set it, and why), signals, and agent notes.
  - Set the tier to anything (`SetLabel`, source "owner", set_by "owner"), or reset to default (`ClearLabel`).
  - A search box over contacts.
  - Contacts that aren't chats (people seen only in groups) are reachable via search.
- **Agents.**
  - Create: name and min tier. The token is shown once, with a copy hint.
  - Edit: min tier, excluded chats (picked from the chat list), webhook URL, and webhook secret ("generate" makes a random 32-byte hex one).
  - "Send test ping" → `Events.TestPing`, with the result shown.
  - Revoke.
- **Audit.** Newest first, paged, with actor, action, target and detail.

All names and message-derived text are untrusted. Rely on `html/template` escaping: never `template.HTML` on data.

## Acceptance (only these tests)

1. Without a session, every page redirects to login or setup, and every POST is refused.
2. A POST with a valid session but a foreign `Origin` is refused.
3. Setup works once. A second setup attempt, once a password exists, is refused.
4. `go vet`, `gofmt`, `./scripts/check-readonly.sh` and `go test ./...` are clean.
5. A manual look: run `make replay` (fixtures; admin on 127.0.0.1:8081). With `curl` and a cookie jar, check:
   - setup, then login
   - the people list shows the six fixture chats with their tiers
   - promoting the Building group to `known` and then resetting it works
   - creating an agent shows a token

   Kill the server afterwards. The owner does the visual run-through.

## Done

Commit on your branch. Final message: what you built, test results, what you checked by hand, deviations, open risks.
