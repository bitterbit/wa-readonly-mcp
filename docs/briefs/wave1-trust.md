# Brief: trust (wave 1)

You implement `internal/trust`: tier defaults, signals, the visibility rule, the demote rule and the renderer. Pure logic; storage is reached only through `trust.Lookup`.

## You own

- `internal/trust/**` (code and tests). Nothing else.
- **Don't edit** `internal/model`, `internal/store`, `internal/replay`, `fixtures/`, `cmd/` or any other package. If the contract (the exported signatures in `internal/trust/trust.go`, or a model type) is wrong or missing something, stop and say exactly what you need in your final note; don't work around it.

## Read first

`internal/model/model.go` (Tier, Facts, Message, Label, Agent, RenderedMessage, Media), `internal/trust/trust.go` (the stubs you replace), `fixtures/synthetic.json` (the data the tests use), and PLAN.md sections "Trust tiers" and "Untrusted envelope". The repo is public: tests use only the synthetic fixtures or handwritten fictional values.

## What to build (replace the STUB bodies; keep the signatures)

**`DefaultTier(f Facts) Tier`**, from PLAN.md, deterministic, no LLM:
- person: saved in the address book → `known`; not saved but the admin replied → `real`; otherwise → `unknown`
- group: created by the admin or the admin posted in it → `real`; otherwise → `unknown`
- never returns `inner` or `spam`. Muted or archived doesn't change the tier (it only lowers pings; that's the events package).

**`Signals(f Facts) []string`**: short, plain facts the agent can reason with, e.g. `not in contacts`, `you never replied`, `you replied before`, `3 groups in common`, `first seen 2 days ago`, `foreign country code +44 (yours: +1)`, `first message has a link`, `first message uses a URL shortener`, `name differs from saved name`. Country codes: derive them from `Phone` and `AdminPhone` (E.164 digits) with a small embedded table of ITU calling-code prefixes (prefix-free, 1–3 digits). Empty phone (e.g. @lid) → no country signal. Only facts; no scores.

**`Resolver.MessageTier(chat, sender)`**: the chat's tier, except a sender whose own tier is `spam` makes the message `spam` (even inside an `inner` group). `FromMe` messages: the caller passes the admin's JID as the sender; the admin is never spam.

**`Visible(agent, chatJID, chatTier)`**: false if the chat is in `ExcludedChats`; else `chatTier >= agent.MinTier`. So `spam` chats are visible only to an agent whose MinTier is `spam`, and then only as metadata (Render enforces that).

**`CanDemote(current, target)`**: allowed only when `target` is a real tier strictly below `current`; returns `ErrPromote` otherwise (equal, higher, unset). This is the only trust write an agent has.

**`Render(in RenderInput) RenderedMessage`**: one message as the agent sees it:
- `inner`, `known`: full text, names, media description.
- `real`, `unknown`: text wrapped in the envelope:
  ```
  <EnvelopeHeader>
  <untrusted-NONCE>
  ...defanged text...
  </untrusted-NONCE>
  ```
  NONCE is `in.Nonce` (one per response). Defang links: `http`→`hxxp`, `://`→`[://]`, dots in bare domains like `bit.ly/x` → `bit[.]ly/x`. Also neutralize anything in the text that looks like an envelope tag (`<untrusted`, `</untrusted`) so a sender can't fake one, even without knowing the nonce. Names (`SenderName`, `ChatName`) and the `ReplyTo` preview are untrusted at these tiers too: single line, control characters removed, defanged, truncated to ~40 runes.
- `unknown` also: `Signals` from the input; `Media` is nil unless `in.Agent.MinTier <= unknown`.
- `real`: media description included (bytes come from get_media later).
- `spam`: metadata only: `ID`, `Chat`, `Sender`, `Time`, `Tier`, `Kind`, `Deleted`, and `Verdict` (the label reason, defanged, one line, ~80 runes). **No** text, names, reply preview, media or signals.
- deleted messages: `Deleted: true`, no text, no media, at every tier.

## Acceptance (the only tests you write)

1. **Defaults table**: one row per rule above, using `model.Facts` literals.
2. **Agents can't promote**: `CanDemote` table (lower ok; equal, higher and unset refused).
3. **Envelope can't be escaped**: render the fixture text of message `FX206` (it contains fake closing tags) at tier `real` with a known nonce; the output contains exactly one `</untrusted-NONCE>`, at the very end, and the fixture's fake tags no longer appear verbatim.
4. **Spam never leaks**: render each fixture message containing `SPAMCANARY` (with sender name `Prize Center SPAMCANARY-name` and chat name set) at tier `spam`; `json.Marshal` of the output contains no `SPAMCANARY`.
5. `go vet ./...`, `gofmt -l .` and `./scripts/check-readonly.sh` are clean; `go test ./internal/trust/` passes.

No other tests. No mocks beyond a tiny in-test `Lookup` if you need one.

## Done

Commit on your branch with a clear message. Your final message: what you built, test results, and anything you chose differently or couldn't do (one short list).
