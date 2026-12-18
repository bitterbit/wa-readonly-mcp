# Brief: mcp (wave 1)

You implement `internal/mcp`: the MCP server agents connect to (streamable HTTP, one bearer token per agent), every tool, the shared `Updates` renderer and the end-to-end smoke script.

## You own

- `internal/mcp/**` (code and tests), `cmd/smoke/**` (a small MCP client program for the smoke test, if you need one), `scripts/smoke.sh`.
- **Don't edit** `internal/model`, `internal/store`, `internal/trust`, `internal/replay`, `fixtures/`, `cmd/wa-readonly-mcp` or other packages. If the contract is wrong or missing something, stop and say exactly what you need in your final note.
- `internal/trust` is being implemented in parallel by another agent. Today it's a pass-through stub with the final signatures. Code against those signatures only.

## Read first

`internal/model/model.go`, `internal/store/*.go` (the queries you use; `Store` implements `trust.Lookup`), `internal/trust/trust.go`, `internal/mcp/mcp.go` (the stubs you replace; keep the signatures), `internal/replay/replay.go`, `fixtures/synthetic.json`, `cmd/wa-readonly-mcp/main.go` (how you're wired and how `serve -replay` / `token -replay` work), and PLAN.md sections "MCP tools", "Trust tiers" and "Who can change tiers". Use the official SDK `github.com/modelcontextprotocol/go-sdk` (already in go.mod, v1.9.1).

## What to build

**`Handler(d Deps) http.Handler`**: streamable HTTP MCP server. Each request needs `Authorization: Bearer <token>` → `store.AgentByToken`; missing, unknown or revoked → 401 before MCP sees it. The authenticated `model.Agent` goes into the request context for the tools. Stateless is fine.

**Tools.** All responses are JSON text content made of `model.RenderedMessage` and small structs. Each call writes one `store.Audit` entry: actor = agent name, action = tool name, target = the chat/JID/message id if any.

| Tool | Args | Notes |
|---|---|---|
| `get_updates` | `cursor?`, `limit?` (default 50, max 200) | Calls `Updates`. |
| `list_chats` | `tier?`, `limit?` (default 50) | Chat JID, name, is_group, tier, last activity. Only visible chats. Chat names follow the same untrusted rules as Render (use trust's rendering; ask in your note if you need a helper exported). |
| `get_messages` | `chat`, `before?`, `after?` (RFC 3339), `limit?` (default 50, max 200) | Not visible → "chat not found" (same error as a nonexistent chat). |
| `search_messages` | `query`, `chat?`, `sender?`, `since?`, `limit?` | `store.Search`, then drop invisible chats. Over-fetch so the limit still fills. |
| `get_media` | `message_id` | `d.WA.Download`. Tier rules as in Render (spam never; unknown only if `MinTier <= unknown`; deleted never). Cap 20 MB (bigger → metadata only). Return image/audio content for those MIME types, an embedded resource otherwise. |
| `get_contact` | `jid` | Name, tier, signals (`trust.Signals`), notes. A spam contact is visible only to MinTier `spam` agents, without name or notes. |
| `search_contacts` | `query`, `limit?` | Same visibility as `get_contact`. |
| `get_status` | – | `d.WA.Status()` (JSON fields only) + the newest outbox seq. |
| `demote` | `jid`, `tier`, `reason` | JID must be visible to the agent, else "not found". Current tier via `trust.Resolver`; `trust.CanDemote(current, target)`; then `store.SetLabel{Source: "agent", SetBy: agent name}`. |
| `annotate` | `jid`, `note` | Visible JIDs only; `store.AddNote{By: agent name}`; note ≤ 500 chars. |

Visibility for every tool: tier via `trust.Resolver{L: store}`; `trust.Visible(agent, chat, chatTier)`; per message, `Resolver.MessageTier` then `trust.Render` with **one** `trust.NewNonce()` per tool call. Invisible chats don't exist for the agent: same error as nonexistent, never "forbidden".

**`Updates(ctx, d, agent, cursor, limit)`**: cursor is an opaque string of the outbox seq. Empty cursor → start from events of the last 24 h. Walk `store.EventsAfter`, skip invisible chats. Multiple events for one message (message, then edit) → render it once, in its current state. Return the seq of the last scanned event as the next cursor, even when everything was filtered out. `More` is true if more events wait. Webhooks (the events package, wave 2) will call this function for their bodies, so keep it free of MCP-request state.

**`scripts/smoke.sh`** (+ `cmd/smoke` if needed), one script, not a suite:
1. build; start `serve -replay fixtures/synthetic.json -data <tmpdir>` on free local ports
2. create two agents with `token -replay`: one `unknown` (broad) and one `known`
3. with an MCP client over streamable HTTP, call every tool once as the broad agent
4. fail if `SPAMCANARY` appears in any response (any agent, any tool)
5. fail if the `known` agent's `list_chats` contains any chat that isn't `inner`/`known`
6. kill the server, exit 0 on success. The events agent will add a webhook step later; leave a clear spot for it.

## Acceptance

1. **Ceilings hold**: an in-process test (`httptest` + SDK client + replay fixtures) shows an agent with MinTier `known` gets nothing from the `real` and `unknown` fixture chats in any tool. With today's trust stub (everything `known`) this test *fails*; that's expected. Write it so it passes once the real trust lands, and say so in your note.
2. **Spam never leaks**: the same harness calls every tool as a MinTier `spam` agent; no output contains `SPAMCANARY`. Same caveat as above.
3. A request without a token, or with a revoked token, gets 401.
4. `make smoke` runs (steps 4–5 may fail until trust lands; everything else passes).
5. `go vet`, `gofmt`, `./scripts/check-readonly.sh` clean.

No per-tool unit tests beyond these.

## Done

Commit on your branch. Your final message: what you built, test results (and which fail only because of the trust stub), and anything you chose differently or couldn't do. Also: whether Claude Code can connect to it. Check with `claude mcp add --transport http wa http://127.0.0.1:PORT/ --header "Authorization: Bearer ..."` against a replay server if `claude` is on PATH; otherwise say you didn't.
