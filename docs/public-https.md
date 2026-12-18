# Public HTTPS for cloud agents

Cloud agents (Claude Duet, Muse) connect from their own servers, so they need a public HTTPS URL. The simplest way from a Pi at home is a **Cloudflare Tunnel**: no open router ports, no certificates, and it publishes only the MCP port. The admin UI is never published.

You need a free Cloudflare account and a domain on it.

## 1. Create the tunnel (Cloudflare dashboard, ~3 min)

1. **Zero Trust → Networks → Tunnels → Create a tunnel → Cloudflared.** Name it, e.g. `wa-mcp`.
2. On the install step, choose **Docker** and copy only the token, the long string after `--token`.
3. **Public hostname:** subdomain `wa-mcp`, your domain, service type **HTTP**, URL `wa-readonly-mcp:8080`. Save.

## 2. Run it next to the server

On the Pi, in the folder with `compose.yaml`:

```sh
echo 'CF_TUNNEL_TOKEN=<token>' >> .env
echo 'WAMCP_MCP_BIND=127.0.0.1' >> .env   # the MCP port leaves the LAN; it's reached through the tunnel only
docker compose --profile tunnel up -d
```

## 3. Check

```sh
curl -s -o /dev/null -w '%{http_code}\n' https://wa-mcp.<domain>/   # 401: up and asking for a token
```

The admin UI must not answer from outside: there's no hostname for it, and it binds to the Pi's loopback.

## 4. Connect an agent

Create an agent token in the admin UI, one per agent, each with its own tier ceiling. Then:

- **Claude (Duet, claude.ai, Desktop):** Settings → Connectors → Add custom connector. URL `https://wa-mcp.<domain>/`, request header `Authorization` = `Bearer <token>`.
- **Claude Code:** `claude mcp add --transport http whatsapp https://wa-mcp.<domain>/ --header "Authorization: Bearer <token>"`
- **Any other MCP client:** the same URL plus the same header.

To revoke an agent, revoke its token in the admin UI. To take everything offline, run `docker compose stop cloudflared`.
