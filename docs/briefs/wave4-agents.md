# Wave 4: connecting cloud agents (Duet first, nothing vendor-specific)

## Decisions (Gal, 2026-12-18)

- **Read path only: MCP over HTTPS with a per-agent bearer token.** Duet, Muse, Claude Code and any other client use the same URL plus their own token. No vendor code in the binary.
- **No webhook work now.** Duet and Muse can't be woken from outside, so they pull: a routine calls `get_updates` every 30 min. If that's too slow, the next step is Gal's own agent, which receives the existing signed webhooks, not more Duet/Muse plumbing. The webhook code stays as it is, idle unless an agent has a URL.
- **Public HTTPS: a Cloudflare Tunnel**, dashboard-managed, with `cloudflared` as an opt-in compose profile (`--profile tunnel`). It publishes the MCP port only. Guide: [docs/public-https.md](../public-https.md).
- **No OAuth.** Claude custom connectors accept a static request header (`Authorization: Bearer <token>`) on all plans ([auth docs](https://claude.com/docs/connectors/building/authentication), [add a custom connector](https://claude.com/docs/connectors/custom/add-unlisted)). OAuth only if Muse turns out to require it.
- **No extra rate limiting.** Tokens are 256-bit random, so they can't be guessed.

## Risk

Cloud scheduled runs may start without custom connectors attached until a client opens the app ([claude-ai-mcp#1229](https://github.com/anthropics/claude-ai-mcp/issues/1229), a duplicate of #1131, still open). Duet chats work. Test the Duet routine before relying on it; the audit log shows whether it called in.

## Steps

1. The tunnel: Gal creates it in the dashboard and gives the token; the lead brings it up on the Pi. Check: the public URL with no token → 401.
2. Duet: add the custom connector; ask in chat "what did my friends' group decide about Friday?"
3. Duet routine every 30 min: "call get_updates with the cursor you saved; tell me only what needs me". Check the next morning that the audit log shows its calls.
4. Muse: same URL and a header if Muse supports one; otherwise decide then.
