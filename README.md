# wa-readonly-mcp

A self-hosted, read-only WhatsApp server for AI agents.

### How it works
Links as a companion device, serves your chats over MCP, pings agents by signed webhook when something new arrives. 

<img width="2126" height="983" alt="snip-2026-12-19-192924" src="https://github.com/user-attachments/assets/75718067-4669-4f7a-ab5b-f2a79ee901b5" />


### Contacts are vetted by you
Avoid strangers jumping into your assistant's inbox:
- labels every chat and sender by trust (priority / known / real / unknown / spam).
- read only, you opt-in into allowing agents to promote contacts between trust tiers.

### State
Working and in daily use since v0.1.0: one Go binary, SQLite, a small admin UI.

**MCP tools:** `get_updates`, `list_chats`, `get_messages`, `search_messages`, `get_media`, `get_contact`, `search_contacts`, `get_status`, plus three that write trust data only, never to WhatsApp: `demote`, `annotate` and the opt-in `promote`. Each agent has its own token and a minimum tier it can see.

## Run it

One container, one volume (`/data`), two ports: MCP on `8080` and the admin UI on `8081`, which compose publishes on `127.0.0.1` only.

- Raspberry Pi: [docs/raspberry-pi.md](docs/raspberry-pi.md)
- VPS: [docs/vps.md](docs/vps.md)
- Backups (`/data` holds your WhatsApp session): [docs/backup.md](docs/backup.md)
- Reach it from hosted agents (Claude, Duet, others) over HTTPS with a Cloudflare Tunnel: [docs/public-https.md](docs/public-https.md)

Try it on synthetic data, without WhatsApp:

```sh
make docker
docker compose -f compose.yaml -f deploy/compose.replay.yaml up -d
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://localhost:8080/   # 401: every call needs a token
docker compose -f compose.yaml -f deploy/compose.replay.yaml down -v
```

Images for `linux/amd64` and `linux/arm64` are published to GHCR on every `v*` tag.

Hacking: `make check` runs what CI runs, and `make replay` serves the synthetic fixtures. The admin UI is styled with Tailwind utility classes: after changing a template in `internal/admin/templates`, run `make css` (a pinned, sha256-checked Tailwind CLI; no Node) and commit the regenerated `internal/admin/static/style.css`.
