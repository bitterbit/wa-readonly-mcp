# wa-readonly-mcp (working name)

A self-hosted, read-only WhatsApp server for AI agents: links as a companion device, serves your chats over MCP, pings agents by signed webhook when something new arrives, and labels every chat and sender by trust (inner / known / real / unknown / spam) so untrusted text reaches agents only as quoted data. It has no code that can send a message.

Not built yet. The plan, the decisions behind it and the phases are in [PLAN.md](PLAN.md); who builds what and how it is checked is in [WORKPLAN.md](WORKPLAN.md).

## Run it

One container, one volume (`/data`), two ports: MCP on `8080` and the admin UI on `8081`, which compose publishes on `127.0.0.1` only.

- Raspberry Pi: [docs/raspberry-pi.md](docs/raspberry-pi.md)
- VPS: [docs/vps.md](docs/vps.md)
- Backups (`/data` holds your WhatsApp session): [docs/backup.md](docs/backup.md)

Try it on synthetic data, without WhatsApp:

```sh
make docker
docker compose -f compose.yaml -f deploy/compose.replay.yaml up -d
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://localhost:8080/   # 401: every call needs a token
docker compose -f compose.yaml -f deploy/compose.replay.yaml down -v
```

Images for `linux/amd64` and `linux/arm64` are published to GHCR on every `v*` tag.
