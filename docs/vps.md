# Run it on a VPS

Same image and compose file as the [Pi guide](raspberry-pi.md); any 64-bit Linux VPS with 512 MB RAM or more works. Prefer the Pi if you can: on a VPS your WhatsApp session key (`/data/wa.db`) lives on someone else's machine.

**Until phase 6 (a tunnel with OAuth) nothing is published to the internet.** Both ports listen on the VPS's `127.0.0.1` only, and you reach them over SSH or WireGuard/Tailscale. Docker's published ports bypass `ufw`, so binding to `127.0.0.1` is what keeps them private, not the firewall.

## 1. Docker

```sh
curl -fsSL https://get.docker.com | sh
sudo usermod -aG docker $USER   # then log in again
```

## 2. Start the server

```sh
mkdir -p ~/wa-readonly-mcp && cd ~/wa-readonly-mcp
curl -fsSLO https://raw.githubusercontent.com/bitterbit/wa-readonly-mcp/main/compose.yaml
cat > .env <<'END'
WAMCP_IMAGE=ghcr.io/bitterbit/wa-readonly-mcp:latest
WAMCP_MCP_BIND=127.0.0.1
END
docker compose up -d
docker compose ps   # wait for "(healthy)"
```

Check that nothing is public: `ss -tlnp | grep -E ':808[01]'` should show `127.0.0.1` only.

## 3. Pair and create a token

From your computer, tunnel both ports:

```sh
ssh -L 8081:127.0.0.1:8081 -L 8080:127.0.0.1:8080 <user>@<vps>
```

Open <http://localhost:8081>, set the admin password, **Pair** (WhatsApp → Settings → Linked devices → Link a device), then create an agent under **Agents** and copy its token.

## 4. Connect Claude Code

While the SSH tunnel is open:

```sh
claude mcp add --transport http whatsapp http://localhost:8080/ \
  --header "Authorization: Bearer <token>"
```

With Tailscale instead of SSH, keep `WAMCP_MCP_BIND=127.0.0.1` and forward the MCP port into your tailnet only:

```sh
sudo tailscale serve --bg --tcp 8080 tcp://localhost:8080
```

Then use `http://<vps-tailnet-name>:8080/`. Keep the admin port on SSH.

## Everyday

- Logs: `docker compose logs -f`
- Update: `docker compose pull && docker compose up -d`
- Back up `/data`, encrypted: [backup.md](backup.md)
