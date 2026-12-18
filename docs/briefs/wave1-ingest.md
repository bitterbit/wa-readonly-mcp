# Brief: ingest (wave 1)

You implement `internal/wa`: whatsmeow as a **receive-only** linked companion device that feeds `model.Sink`. You also implement media download (it's small, and `get_media` needs it).

## You own

- `internal/wa/**` only.
- **Don't edit** `internal/model`, `internal/store`, `cmd/`, `scripts/` or other packages. If the contract is wrong or missing something, stop and say exactly what you need in your final note.
- **Never pair or connect to WhatsApp yourself.** There's no QR scan available to you, and the owner's real account must not be touched by an unattended agent. The lead runs the live check with the owner after you finish. You work from the whatsmeow source (in the Go module cache) and `cmd/spike/main.go`, which already pairs and logs event shapes.

## The read-only rule (non-negotiable)

Never call `SendMessage`, `SendPeerMessage`, `SendPresence`, `SendChatPresence`, `MarkRead`, `RevokeMessage`, `BuildRevoke`, `SendMediaRetryReceipt`, any `Set*` / group / profile / privacy / blocklist method, `RejectCall`, `SubscribePresence` or `DangerousInternals`. Leave `AutomaticMessageRerequestFromPhone` false. `./scripts/check-readonly.sh` enforces this; it must pass. `Logout` is allowed but not needed yet.

## Read first

`internal/model/model.go` (Sink, Message, MediaRef, Chat, Contact, Status, WA), `internal/wa/wa.go` (stubs; keep the signatures), `internal/store/ingest.go` (what the sink does with your calls), `cmd/spike/main.go` (working pairing + event handling), `cmd/wa-readonly-mcp/main.go` (how you're wired), PLAN.md "Read-only, concretely" and "Trust tiers" (for what facts matter). whatsmeow is pinned in go.mod; read its source in `$(go env GOMODCACHE)/go.mau.fi/whatsmeow@v0.0.0-20260929112325-8b41cfe6d9c4`.

## What to build

**Session store**: `sqlstore.New(ctx, "sqlite", "file:<DBPath>?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", log)` with the modernc driver (no CGO). `wa.db` mode 0600. `store.SetOSInfo("wa-readonly-mcp", ...)` so the phone's linked-devices list shows a clear name.

**`Run(ctx)`**:
- No session: get the QR channel and keep refreshing codes until paired (re-request after a timeout, with a short pause). Expose the current code via `Status().QRCode`, and also write it as `<dir of DBPath>/qr.png` (0600, deleted once paired) using `github.com/skip2/go-qrcode`, plus a log line saying where it is. The admin UI will show it later.
- Connected: `SetOwner(own JID without device part)`. `GetJoinedGroups` → `UpsertChat` (name, is_group, `CreatedByMe` when the group's owner is us) and `SetGroupMembers`. Then the contact sync below.
- Auto-reconnect on (default). On `LoggedOut`: Status shows `NeedsQR`, and pairing starts again.
- Return when ctx is done (disconnect cleanly).

**Events → Sink**:
- `*events.Message`:
  - **Ignore:** status broadcast, newsletters/channels, reactions, and protocol messages other than edit and revoke.
  - **Map to `model.Message`:** kind; text or caption; `MediaRef` from the media message's DirectPath, MediaKey, FileSHA256, FileEncSHA256, FileLength, Mimetype, Seconds, PTT and FileName; `ReplyToWA` from ContextInfo.StanzaID; `MentionsMe` if MentionedJID contains the owner, or the quoted participant is the owner.
  - **Edits** (`IsEdit`, or ProtocolMessage MESSAGE_EDIT) → `EditMessage`. **Revoke** → `DeleteMessage`.
  - **Other content** (polls, locations, contact cards) → `KindOther` with a short description as text.
- `*events.HistorySync`: each conversation:
  - → `UpsertChat`: name; muted if the mute end time is in the future; archived.
  - each message → `AddMessage` with `History: true`, so the backlog never pings. Parse with `cli.ParseWebMessage`.
- Contacts:
  - On `AppStateSyncComplete`, on `*events.Contact` and on `*events.PushName`: `UpsertContact` from `cli.Store.Contacts`.
  - `SavedName` = FullName, falling back to FirstName. Also PushName and BusinessName. Keep SavedName empty for people not in the address book.
  - A message's `Info.PushName` also updates PushName.
- **@lid normalization:** if the sender or chat is `@lid`, map it to the phone JID with `Info.SenderAlt` or `cli.Store.LIDs.GetPNForLID`. If there's no mapping, keep the LID.
- Update `LastMessageAt` for `Status()`.

**`Download(ctx, ref)`**: `cli.DownloadMediaWithPath` with the ref's fields and the media type from the MIME type. On failure (expired media and so on), return the error. **Never** send a media retry request.

**`Status()`**: Connected, NeedsQR, QRCode, OwnerJID, LastMessageAt, Mode "live", Version. Safe for concurrent use.

## Acceptance

1. `go build ./...`, `go vet ./...`, `gofmt -l .`, `./scripts/check-readonly.sh` clean.
2. A small table test of your pure mapping function (`*events.Message` built from protos → `model.Message`, or skip/edit/revoke) covering text, image with caption, voice note, reply + mention, edit, revoke, reaction (ignored), status broadcast (ignored). Handwritten fictional values only. No mocks of the whatsmeow client.
3. A note for the lead's live check: what to look for in the logs, and anything you couldn't verify without a live connection.

## Done

Commit on your branch. Your final message: what you built, test results, open risks, and anything you chose differently.
