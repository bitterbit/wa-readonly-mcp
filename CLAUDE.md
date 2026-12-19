# wa-readonly-mcp

Read-only WhatsApp → MCP server. Go, whatsmeow, SQLite. Design and decisions: PLAN.md.
WORKPLAN.md and docs/briefs are build history, not rules.

## Invariants (breaking one blocks the PR)
1. Never sends to WhatsApp. Only internal/wa imports whatsmeow. No send, presence, read-receipt,
   revoke, media-retry, group, profile or privacy calls, also not via method values or wrappers.
   AutomaticMessageRerequestFromPhone stays off. scripts/check-readonly.sh is a grep tripwire, not
   proof: read new internal/wa code yourself.
2. Everything an agent receives (tool results, get_updates, webhook bodies, errors) passes
   trust.Visible (MinTier, ExcludedChats) and is rendered by view.render / trust.Render / contactOf.
   Missing and not-visible give the same errNotFound and never echo the argument.
   get_updates and webhooks must render identically.
3. Text from real/unknown tiers is untrusted: bodies in the nonce envelope, names, previews and file
   names through cleanLine. Spam: metadata and verdict only. Flag any new field (names, quotes,
   notes, reasons, group names) that skips this.
4. Agents may lower tiers; raising a tier needs CanPromote. Text agents write (notes, demote and
   promote reasons) never goes back to agents: it would be a hidden channel between them.
5. The store has one SQLite connection: no query while rows are open, and no s.db call inside a tx.

## Review focus
Flag: leaks across tiers or ceilings, bypasses of the above, and code that is more complex than it
needs to be (KISS: suggest the simpler version). Ignore internal/admin/static/style.css (generated
by `make css`).

## Tests and checks
Keep committed tests minimal: one focused case per behavior, extending existing tests and
fixtures before adding new ones. Run `make check` (gofmt, vet, check-readonly, tests) and `make smoke`.
