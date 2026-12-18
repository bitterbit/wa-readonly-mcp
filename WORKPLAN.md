# Work plan: who builds what, and how it's checked

Companion to [PLAN.md](PLAN.md). Implementers are coding agents (Claude Code), each in its own git worktree and branch. A **lead** (one Claude session with Gal) owns the contracts, reviews and merges. Gal does only what needs a human: scan the QR code, run the OTP test, create the GitHub repo, connect Duet.

## Principles

- **Contracts before parallel work.** The lead writes the shared types, the SQLite schema and the package interfaces first. Agents code against them and don't change them; a contract change goes through the lead.
- **One agent, one package.** No two agents edit the same files, so merges stay trivial.
- **Synthetic data only.** The repo is public. Tests and fixtures never contain real messages, names or numbers. The spike records the *shapes* of whatsmeow events; the fixtures are handwritten from those shapes.
- **No live WhatsApp needed to develop.** A fixture replayer feeds the same ingest path as whatsmeow, so every agent except the ingest agent works offline.
- **At most 3 agents at once.** More gives merge churn and review load for little speed.

## Package map (the split)

| Package | Owns | Agent |
|---|---|---|
| `internal/model` | Shared types: Chat, Sender, Message, Media ref, Tier, Event, Agent | Lead |
| `internal/store` | SQLite schema + migrations, queries, FTS5 search, edits and deletes | Lead (it's the contract) |
| `internal/replay` | Loads synthetic fixtures (JSON) into the same ingest interface | Lead |
| `internal/wa` | whatsmeow: pair, connect, presence off, events → ingest, contact sync, media download, status | **Agent: ingest** |
| `internal/trust` | Default tiers, signals, demote/annotate, ceiling filter, the renderer (envelope, nonce, defanged links, spam → metadata) | **Agent: trust** |
| `internal/mcp` | MCP server and tools, token auth, audit log writes | **Agent: mcp** |
| `internal/events` | Outbox, batcher (tier rules, debounce, digest), webhook sender (HMAC, retries) | **Agent: events** |
| `internal/admin` | Local web UI: pair QR, health, tiers, agents/tokens, webhooks, audit | **Agent: admin** |
| `cmd/`, `deploy/`, CI | Main wiring, Dockerfile, compose, GitHub Actions, docs | Lead, then a **packaging** agent |

## Waves

**Wave 0: spike + skeleton (lead and Gal, serial, ~1–2 days)**
1. The PLAN.md phase 0 spike: link a device (Gal scans the QR), log event shapes, the OTP test (Gal), contact names, history depth.
2. Write `model`, `store`, `replay`, the interfaces each package implements, `cmd/` wiring with stubs, and the forbidden-symbol CI check.
3. Write ~20 synthetic fixture messages: one priority group, one known DM, a real building group, an unknown first-contact with a link, a spam sender with a prompt-injection text, an edit, a delete, a voice note, an image.
- Gate: `go build` and `go vet` pass; replay loads the fixtures into SQLite.

**Wave 1: three agents in parallel**
- **ingest:** real whatsmeow into the ingest interface (needs Gal for one QR scan).
- **trust:** defaults, signals, ceiling filter, renderer. Pure logic, no I/O.
- **mcp:** all tools over `store`, using `trust`'s interface (a pass-through stub until trust merges), including `get_updates` and the shared `mcp.Updates` renderer that webhooks reuse. Also writes `scripts/smoke.sh`.
- Gate: the end-to-end smoke test (below) passes on replayed fixtures, and Claude Code on the LAN reads Gal's real chats.

**Wave 2: three agents in parallel**
- **events:** batcher and webhooks over the outbox, reusing `mcp.Updates` for bodies; adds the ping step to `scripts/smoke.sh`.
- **admin:** web UI over `store` and `trust`.
- **media:** `get_media` (the ingest agent continues, since it knows `wa`).
- Gate: the smoke test grows its ping step; a manual 10-minute run-through of the admin UI.

**Wave 3: packaging (one agent)**
- Multi-arch image, compose, the Pi and VPS guides, `/data` backup.
- Gate: a fresh `docker compose up` on the Pi plus a QR scan works in under 10 minutes (Gal).

**Wave 4: exposure (lead + one agent, after a spike)**
- The OAuth decision (own minimal server or Cloudflare Access), the tunnel, connecting Duet and Muse (Gal).

## Each agent's brief

Every task given to an agent contains:
- the package it owns and the files it must not touch
- the interfaces from `model` / `store` it codes against
- the relevant PLAN.md sections (copied in, not "go read everything")
- its acceptance checks (below)
- "done" = the checks pass, plus a short note on anything it couldn't do or chose differently

## How it's checked (deliberately small)

**1. Security invariants: the only tests that are required.** Each is cheap and catches the failures that actually matter:

| Invariant | Check |
|---|---|
| Nothing can send | `scripts/check-readonly.sh`: only `internal/wa` imports whatsmeow, and it calls no send, presence, read, revoke, retry, group or profile method |
| Spam text never leaks | Replay fixtures, call every MCP tool and capture every webhook; the spam fixture's text appears in none of them |
| Ceilings hold | An agent with a `known` ceiling gets nothing from the `real` and `unknown` fixtures |
| Agents can't promote | `demote` to a higher tier is refused; there is no other trust write in MCP |
| The envelope can't be escaped | A fixture whose text contains a fake closing delimiter stays inside the envelope |
| Webhooks are signed | A receiver verifies the HMAC; a wrong secret fails |

**2. A few unit tests where the logic branches.** The trust defaults (table-driven, one row per rule) and the batcher timing (fake clock: priority ~1 min, known ~5 min, real → digest). Nothing else needs unit tests.

**3. One end-to-end smoke test** (`make smoke`, also in CI): start the binary with replay, call each MCP tool once with an MCP client, start a local webhook receiver, and check that the priority fixture produces a ping. It's one script, not a suite.

**4. Human checks per wave:** the "Done when" lines in PLAN.md, run once by Gal on real data. Short, listed, ticked off in the PR.

**Review:** the lead reviews every PR against the contract and runs `/code-review` (medium). PRs that touch `trust`, `mcp` auth or the admin login also get `/security-review`.

**Deliberately not done:** coverage targets, mocks of whatsmeow, UI or browser tests, load tests, a test per MCP tool beyond the smoke call, tests for edge cases already in the invariants.

## Human-only steps (Gal)

| When | Step |
|---|---|
| Wave 0 | Scan the QR code; send yourself an OTP and report whether it showed up |
| Wave 1 | One QR scan for the ingest agent's live check |
| Before the first push | Pick the name, create the public GitHub repo |
| Wave 3 | Run the fresh install on the Pi |
| Wave 4 | Add the custom connector in Duet and in Muse; set up their scheduled `get_updates` tasks |
