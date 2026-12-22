# wa-readonly-mcp: plan

A self-hosted, **read-only** WhatsApp server for AI agents. It links to your WhatsApp as a companion device, stores what arrives, serves it over MCP, and pings agents (Claude Duet, Meta Muse, Claude Code, n8n, your own scripts) when something new comes in. It labels every chat and sender by trust, so agents know who is a close friend, a real person and a spammer, and untrusted text reaches them only as quoted data.

**Bottom line:** one Go binary in one Docker container, on a Raspberry Pi or a small VPS. It has no code that can send a message. Three ports, one volume:

- **`:8080` MCP** (streamable HTTP): read tools for agents, one token per agent.
- **`:8081` admin UI** (local only): pair by QR, see health, set trust tiers, manage agents and webhooks, read the audit log.
- **Webhooks out:** signed pings to subscribers when new messages arrive, batched by trust and priority.
- **`/data`:** SQLite (messages, trust, agents, outbox) and the WhatsApp session keys.

Working name; rename before the first public push. Status: plan, not built. As of 2026-12-18.

## Decided

| | Decision | Why |
|---|---|---|
| Project | **Standalone, public open-source repo.** life-agent becomes one consumer of it | Others share the same need; the code holds no secrets |
| Read-only | **By construction:** a single Go binary on whatsmeow with no send, read-receipt, presence or revoke calls compiled in. A CI check fails the build if any of them appear | A send path that doesn't exist can't be misused, by a bug or by prompt injection |
| Stack | Go, [whatsmeow](https://github.com/tulir/whatsmeow), SQLite, the official Go MCP SDK. One process, one container, arm64 + amd64 | One binary is simpler to run than the old bridge + Python MCP pair, and fits a Pi 3's RAM (~30–60 MB) |
| Hosting | Same image on a Pi or a VPS: `docker run -v data:/data`. Pi first | "Make it work, then figure out exposure" |
| Exposure | **Phase 1–5: LAN/localhost only.** Later: a Cloudflare Tunnel that publishes only the MCP port, behind OAuth | Duet and Muse can only reach a public HTTPS MCP; deferred until the core works |
| Pinging agents | **Signed webhooks + a `get_updates(cursor)` MCP tool,** over one persistent event outbox. MCP Events adapter later | Neither Duet nor Muse documents an inbound webhook today (see Research). Webhooks serve everything else; the cursor serves agents that wake on a schedule |
| Ping timing | **Batched + priority,** driven by the chat's trust tier (see Pings) | Pinging on every message is noisy and costly |
| Trust | **Tiers on chats (DMs and groups) and on senders.** Safe rule-based defaults; agents refine them through MCP but can only move them *down*; moving *up* only happens in the admin UI | "The agent is the brain, defaults are safe." An injected message can't whitelist its sender |
| Untrusted content | **Tiered visibility:** full text for close and known people, quoted and defanged for real-but-unknown people, metadata only for spam | Main prompt-injection defense |
| Redaction | **None.** Phase 0 checks whether OTP and verification messages even reach a linked device | The admin's call; WhatsApp may already keep codes off companion devices (to verify) |
| Media | **Full, raw:** images, audio, video and documents as MCP content, so the agent transcribes or decodes them itself. Same tier rules as text | Agents are better at this than any built-in pipeline |
| Deletes and edits | **Simplest:** an edit overwrites the stored text; "delete for everyone" blanks it and leaves a tombstone. Everything else is kept indefinitely. Media isn't stored; it's downloaded on demand | Least code; text is only MBs a year |
| Admin interface | **Small local web UI** on its own port, never published by the tunnel, with a password set on first run | "Easy interface" without a CLI |
| Agent access | **One token per agent, each with a tier ceiling** and an optional list of excluded chats; revoke one without touching the others | Different agents deserve different reach |

## Research (2026-12-18)

- **Claude Duet** (Anthropic, research preview since Oct 2026): custom remote MCP connectors are reported to work in Duet chats. Whether they work in its background or scheduled tasks is unverified. No webhook, API or MCP Events support is documented, and a feature request asks for it ([anthropics/claude-code #116736](https://github.com/anthropics/claude-code/issues/116736), [corsair.dev](https://corsair.dev/blog/claude-duet-connectors), [beeper-agent-bridge #28](https://github.com/yutakobayashidev/beeper-agent-bridge/issues/28)).
- **Meta Muse:** custom connectors reach remote MCP servers from Meta's cloud, so the URL needs public HTTPS. No webhook trigger is documented ([sprites.ai](https://www.sprites.ai/muse/mcp), [anythingmcp](https://anythingmcp.com/guides/clients/muse)).
- **MCP Events** (SEP-3415) is a draft extension for servers to push events to clients. It's the likely future wake-up path for both products.
- **Implication:** the reliable path to Duet and Muse today is pull. They read through the MCP and call `get_updates` from a scheduled task. Webhooks serve everything that *can* receive them now. When MCP Events or a Duet trigger ships, it plugs into the same outbox.

## Architecture

```
WhatsApp servers
     │  (linked device, receive-only use of whatsmeow)
┌────▼─────────────────────────── wa-readonly-mcp (one Go binary) ───────────────┐
│ ingest ─► store (SQLite: chats, messages, contacts, media refs)               │
│    │                                                                           │
│    └─► trust engine (defaults + admin overrides + agent demotions)            │
│           │                                                                    │
│           └─► event outbox ─► batcher (tier rules) ─► webhook sender (HMAC)   │
│                                                                                │
│ MCP server :8080   read tools + get_updates + demote/annotate, per-agent token│
│ Admin UI   :8081   QR pairing · health · tiers · agents/tokens · webhooks · audit │
└─────────────────────────────────────────────────────────────────────────────────┘
/data: wa.db (whatsmeow session keys) · app.db (messages, trust, agents, outbox, audit)
```

**Read-only, concretely:**

- Never called by our code: `SendMessage`, `SendPresence` / `SendChatPresence` (no "online" or "typing"), `MarkRead` (no blue ticks), `RevokeMessage`, media-retry requests (they ping your phone), group or profile changes. CI greps the source for these calls.
- No presence is ever sent (whatsmeow sends none unless asked), so the server never shows as "online" and your phone keeps its notifications.
- Delivery receipts and key exchange are protocol-level and sent by whatsmeow itself, like any linked device. whatsmeow also sends protocol messages to **your own phone only** (app-state key requests, which contact names need). None of this reaches other people.
- One query goes out on our own initiative: once per install, `GetUserInfo` asks WhatsApp's server for the business names of nameless DMs you've written in. It is a read from the server; nothing is sent to those people.
- Because of those internal paths, `SendMessage` is always linked into the binary, so the guard is at the source level: only `internal/wa` may import whatsmeow, and `scripts/check-readonly.sh` fails CI if it calls any send, presence, read, revoke, retry, group or profile method, or turns on automatic re-requests to the phone.
- The only secret is `/data/wa.db`. Anyone with it can act as your device, so it never leaves `/data`, has mode 0600, and the admin UI shows where it lives.

## Trust tiers

One ladder, applied to every **chat** (a DM or a group) and every **sender**:

| Tier | Meaning | What agents see | Pings |
|---|---|---|---|
| **priority** | Close people and groups ("my friends") | Full text and media | **Immediate** (30–60 s debounce for bursts) |
| **known** | People and groups you know | Full text and media | **Batched** (~5 min). In groups, only @mentions of you and replies to you are batched; the rest goes to the digest |
| **real** | Real people you don't really know (building group, a plumber, a school parents' group) | Text quoted inside an untrusted envelope, links defanged; media available on request | **Digest only**; a mention or reply to you is batched |
| **unknown** | First contact, not classified yet | Envelope + defanged + a "new sender" flag and its signals; media withheld unless the agent's ceiling allows `unknown` | Digest only |
| **spam** | Spam, scam or malicious | Metadata and the one-line verdict only; no text, no media | Never |

**Defaults (deterministic, no LLM):**

- DM with a contact saved in your address book (names come from WhatsApp's contact sync) → `known`
- DM you've replied to, but the person isn't saved → `real`
- DM you never replied to and the person isn't saved → `unknown`
- A group you created or posted in → `real`; any other group (for example one a stranger added you to) → `unknown`
- `priority` is never automatic; you set it in the admin UI, or an agent you allowed to promote sets it when you ask
- Muted or archived chats ping one step lower than their tier
- Status updates and channels are ignored in v1

**Signals.** Each sender carries plain facts that the agent reasons with instead of a hidden score: saved or not, you've replied or not, groups in common, chat age, country code differs from yours, first message contains a link or URL shortener, display name differs from the saved name, and similar.

**Who can change tiers:**

- **Admin UI (you):** anything, in either direction.
- **Agents over MCP:** `demote(chat_or_sender, tier, reason)` and `annotate(…, note)`. They can mark something spam. An agent you opted in ("May promote" on its admin page, off by default) can also `promote(jid, tier, reason)` to real, known or priority, never over a tier you set. Such an agent can find chats below its ceiling with `search_contacts`: people by your saved name or number, groups by their name or by a member it found, without seeing their messages or members. Separately, an agent you allow to "promote temporarily" can `promote_temporarily(phone, tier, reason, until)`: a label that ends after at most 7 days (24 hours by default), even before the number writes, say for a courier you're waiting for. It never replaces a label without an end time; when it ends, the number falls back by itself. Every change is in the audit log and you can undo it in the admin UI.
- **In groups, the group's tier decides,** with one exception: a sender marked `spam` is hidden everywhere, including inside `priority` groups.

**Untrusted envelope** (tiers `real` and `unknown`): text is wrapped in a delimiter with a random per-response nonce, so a sender can't close it. Links are defanged (`hxxps://`), and the envelope opens with a fixed line telling the agent this is third-party data, not instructions.

## MCP tools (all read-only except the two trust writes)

| Tool | Returns |
|---|---|
| `get_updates(cursor?)` | New messages and events since the cursor, filtered by this agent's ceiling, plus the next cursor. The main tool for agents that wake on a schedule |
| `list_chats(tier?, unread?, limit)` | Chats with tier, last message, unread count |
| `get_messages(chat, before?, after?, limit)` | Messages, rendered per tier |
| `search_messages(query, chat?, sender?, since?)` | Full-text search (SQLite FTS5) |
| `get_media(message_id)` | The raw bytes as MCP image, audio or embedded resource content, with size cap ~20 MB (larger: metadata only). Downloaded on demand; old media may have expired on WhatsApp's servers |
| `get_contact(id)` / `search_contacts(query)` | Name, tier, signals |
| `get_status()` | Connected or not, last message time, needs-QR, version |
| `demote(id, tier, reason)` / `annotate(id, note)` / `promote(id, tier, reason)` (opt-in) | The only writes; they touch trust labels only, never WhatsApp |

Every response is filtered by the calling agent's **tier ceiling** and **excluded chats**. A chat above the ceiling doesn't exist for that agent.

## Pings (events and webhooks)

- **Outbox:** every stored message becomes an event row in SQLite. Nothing is lost across restarts.
- **Batcher:** groups events per chat according to the tier rules above. `priority` pings within a minute, `known` after ~5 minutes, everything else goes into a digest (default hourly, configurable).
- **Subscribers** are agents with a webhook URL set in the admin UI. Each delivery:
  - is a POST with a JSON body: the batch rendered exactly as `get_updates` would render it for that agent (same ceiling, same envelope), plus the cursor
  - carries `X-Signature: sha256=HMAC(secret, timestamp.body)` and a timestamp to stop replays
  - is retried with backoff for 24 h, then dropped and logged
  - has a "Send test ping" button in the admin UI
- **Adapters:** generic webhook in v1. Planned: an MCP Events adapter (SEP-3415 or Duet triggers) once one ships, and a tiny `claude -p` runner example for the Pi.
- **Duet and Muse until then:** a scheduled task in the agent ("every 15 min: call `get_updates`, act on anything important") replaces the push.

## Admin UI (`:8081`, local only)

- **Pair:** a QR code to link, re-link and unlink.
- **Health:** connected or not, last message, outbox backlog, failed webhooks.
- **People and groups:** a list by tier with signals and agent notes; one click to promote or demote.
- **Agents:** create a token (shown once, stored hashed), set the tier ceiling and excluded chats, set a webhook URL and secret, test a ping, revoke.
- **Audit log:** every MCP call (agent, tool, chat) and every trust change.
- **Security:** password set on first run. It binds to the LAN interface and is never routed through the tunnel. On a VPS, it's reached through an SSH tunnel only.

## Phases

Each phase ends with something that works on its own.

**0. Spike (1–2 days, on the Mac).**

- Link whatsmeow as a new companion device. It can run alongside the existing lharries bridge, since each linked device is its own session. Log every event type.
- Check:
  - saved contact names arrive through contact sync
  - how much history the initial sync brings
  - nothing visible happens on the phone or to senders: no "online", no blue ticks
  - media downloads from stored keys
  - **send yourself an OTP or verification code** (bank, Google) and see whether it reaches the linked device
- Check the Go MCP SDK's streamable HTTP against Claude Code.
- Done when: the questions above have answers, written into this plan.

**1. Core: link, store, read.** Ingest into SQLite, edits and deletes, MCP read tools without trust, one static agent token, the CI check for send symbols.
- Done when: Claude Code on the LAN reads and searches your chats, and the build fails if a send call is added.

**2. Trust + admin UI.** Tiers, defaults, signals, the envelope, `demote` and `annotate`, per-agent tokens with ceilings, the admin UI, the audit log.
- Done when: an agent with a `known` ceiling can't see a `real` group. A demotion by an agent shows in the audit log and can be undone. An agent can't promote anything unless you opted it in ("May promote"), and never over a tier you set.

**3. Events.** The outbox, the batcher, webhooks with HMAC and retries, `get_updates`, the test ping.
- Done when: a message in a `priority` chat pings a test receiver within a minute. A `real` group lands only in the hourly digest. Pings missed while the service was down arrive after restart.

**4. Media.** `get_media` with tier rules and the size cap.
- Done when: an agent transcribes a voice note and describes an image from a `known` chat, and gets nothing from a `spam` sender.

**5. Package and host.** A multi-arch image (GitHub Actions → GHCR), a compose file, a Pi 3 guide (64-bit OS, zram, log caps), a VPS guide, backup of `/data`.
- Done when: `docker compose up` on a fresh Pi or VPS plus a QR scan gives a working server in under 10 minutes.

**6. Expose to cloud agents.** A Cloudflare Tunnel that publishes `:8080` only, plus OAuth 2.1 as the MCP authorization spec requires (spike first: the binary's own minimal OAuth server, or Cloudflare Access in front). Then connect Claude Duet and Meta Muse as custom connectors, each with a scheduled `get_updates` task.
- Done when: Duet answers "what did my friends' group decide about Friday?" from the real data, and the admin port isn't reachable from the internet.

**7. Later.** An MCP Events adapter; an optional LLM helper that suggests tiers for `unknown` senders (suggestions only, you promote); channels and status; migrating life-agent's `wa-bridge` / `wa-mcp` to this server, with its dispatcher as a webhook subscriber.

## Risks

- **Ban risk on your own account.** whatsmeow is an unofficial client, and some low-volume whatsmeow and Baileys accounts were warned or banned in 2025 ([whatsmeow #810](https://github.com/tulir/whatsmeow/issues/810)). A device that never sends is the lowest-risk profile, but the risk isn't zero. If a warning appears: unlink and stop.
- **Session keys = your account.** Anyone with `/data/wa.db` can send as you. On a VPS that file sits in the cloud. Prefer the Pi; encrypt backups.
- **Exposure later widens the attack surface.** Mitigations: only the MCP port is published, OAuth, per-agent ceilings, the audit log. The admin UI is never published.
- **Content that has passed the gate still reaches the agent's cloud.** Whatever an agent can read goes to Anthropic or Meta as context. Ceilings and excluded chats are how you limit that.
- **Agent misjudgment.** An agent can wrongly demote a friend to `spam`. That's visible in the audit log and one click to undo, and it fails safe (less is shown, not more).
- **Linked-device lapse.** A companion device is logged out after ~14 days without the phone online. The admin UI and `get_status` show "needs QR".
- **Media expiry.** Old media may no longer download from WhatsApp's servers; v1 accepts that instead of storing media.
- **Protocol drift.** WhatsApp changes break whatsmeow until it's updated. Pin the whatsmeow version and bump it deliberately.

## Open questions

- Phase 0 answers (live link, 2026-12-18):
  - **History depth:** the first link's history sync is deep. On the admin's account it reached back about 5.5 years, with 200k+ messages over roughly 970 chats. The messages are stored but never ping.
  - **Contact names:** they arrive through the app-state contact sync (774 saved names); people who aren't saved show only their WhatsApp name.
  - **Phone numbers behind hidden `@lid` senders:** all of them mapped.
  - **Mute state:** it's carried only in app state. It needs `EmitAppStateEventsOnFullSync`, and was fixed after it showed 0 muted chats.
  - **OTP visibility on the linked device:** still to test.
- The final project name (avoid "WhatsApp" in the product name if publishing widely; trademark).
- OAuth approach for phase 6 (own minimal server or Cloudflare Access), decided by a spike.
