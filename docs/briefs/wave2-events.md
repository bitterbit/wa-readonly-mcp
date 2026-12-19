# Brief: events (wave 2)

You implement `internal/events`: the batcher that turns outbox events into webhook pings by trust tier, and the sender (HMAC-signed, retried for 24 h). Pull-based agents use `get_updates`, which already exists. You are the push side.

## You own

- `internal/events/**` (code and tests).
- The two `webhook_*` tables in `internal/store/schema.sql`. Redesign them freely; no data exists yet. Touch no other table.
- In `cmd/wa-readonly-mcp/main.go`, only:
  - `-webhook URL` and `-webhook-secret S` flags on the `token` subcommand, saved with `store.UpdateAgent`
  - one optional timing flag on `serve` if smoke needs it (see below)
- The webhook step of `scripts/smoke.sh` and `cmd/smoke` (there's a marked spot).
- **Don't edit** model, the rest of store, trust, mcp, replay, fixtures, admin or wa. If the contract blocks you, stop and say exactly what you need.

## Read first

- `internal/events/events.go`: the stubs; keep `New`, `Run`, `TestPing`, `Health` and their signatures
- `internal/model/model.go`
- `internal/store/*.go`: `EventsAfter`, `Agents`, `Message`, `Chat`, `DB()`, `Audit`
- `internal/mcp/mcp.go`: `RenderEvents` renders a set of events for an agent exactly as `get_updates` does; webhook bodies must use it
- `internal/trust/trust.go`: `Resolver.Tier`, `Visible`
- `fixtures/synthetic.json`
- `scripts/smoke.sh` and `cmd/smoke`
- PLAN.md sections "Pings" and "Trust tiers"

## Ping rules (PLAN.md)

Applied per agent with a webhook URL and secret that isn't revoked. Each outbox event gets one class from its chat tier and its message:

| Chat tier | Class |
|---|---|
| `inner` | **immediate**: send once the chat has been quiet for 30 s, and at most 60 s after the first pending event |
| `known` DM | **batched**: about 5 minutes after the first pending event |
| `known` group | batched only for messages with `MentionsMe`; everything else goes to the digest |
| `real`, `unknown` | **digest** (hourly); a `MentionsMe` message is batched |
| `spam`, or a spam sender | never |

- A muted or archived chat drops one class: immediate becomes batched, and batched becomes digest.
- These never ping on their own: the admin's own messages (`FromMe`), edits, deletes, and chats the agent can't see (`trust.Visible`). Mark them handled without sending.
- One delivery may carry several chats. Merge whatever is due for an agent into one POST.

## Delivery

- **POST JSON:**
  ```json
  {"type":"immediate|batched|digest|test","agent":"<name>","sent_at":"<RFC3339>","messages":[RenderedMessage…],"latest_seq":"<n>"}
  ```
  The `messages` come from `mcp.RenderEvents` with the events of the batch.
- **Headers:** `X-Timestamp: <unix seconds>` and `X-Signature: sha256=<hex HMAC-SHA256(secret, timestamp + "." + body)>`.
- **Retries:** a non-2xx response or a network error is retried with exponential backoff, starting at 30 s and capped at 1 h. After 24 h the batch is dropped, with one audit entry (actor "events", action "webhook.dropped").
- **Persistence:** everything goes through SQLite, so a restart loses nothing. Pending batches resume, and events that arrived while the service was down are picked up.
- **`TestPing`:** sends a signed `test` delivery with no messages, right away, and returns the HTTP error if there is one.
- **`Health`:** counts of pending and dropped batches, and the last successful send.
- Use the injected `now` everywhere, so tests can run on a fake clock. `Run` ticks every few seconds.
- Write a short **receiver verification snippet** (Go or shell + openssl) as a doc comment, so people can check signatures.

## Acceptance (only these tests)

1. **Batcher timing**, with a fake clock and the replay fixtures:
   - an `inner` event is sent between 30 and 60 s
   - a `known` DM event is sent at about 5 min
   - a `real` group event without a mention goes only into the digest
   - a `real` group message with `MentionsMe` is batched
   - the spam fixtures are never sent
2. **Webhooks are signed:** a test receiver verifies the HMAC; a wrong secret fails verification.
3. **No spam leak in webhooks:** across every delivery the timing test produced, no body contains `SPAMCANARY`.
4. **`make smoke` gains a webhook step:**
   - start a local receiver
   - create an agent with a webhook
   - check that the inner fixture's ping arrives with a valid signature and no `SPAMCANARY`
   - keep the whole smoke run under 2 minutes; a serve flag that shortens the timings is fine
5. `go vet`, `gofmt`, `./scripts/check-readonly.sh` and `go test ./...` are clean.

## Done

Commit on your branch. Final message: what you built, test and smoke results, deviations, open risks.
