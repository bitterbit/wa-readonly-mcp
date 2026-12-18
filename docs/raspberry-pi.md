# Run it on a Raspberry Pi

For a Pi 3 B+ or newer (1 GB RAM is enough: the server uses ~30–60 MB). About 10 minutes.

## 1. OS and Docker

Flash **Raspberry Pi OS Lite (64-bit)** with Raspberry Pi Imager. In its settings, set a hostname, a user and turn on SSH. Boot, then from your computer:

```sh
ssh <user>@<pi-host>.local
sudo apt update && sudo apt full-upgrade -y
curl -fsSL https://get.docker.com | sh
sudo usermod -aG docker $USER
exit   # log in again so the docker group applies
```

## 2. Swap on zram and log caps

Check `swapon --show`. If it lists `/dev/zram0`, zram is already on (newer Pi OS); skip to the log caps. Otherwise:

```sh
sudo apt install -y zram-tools
printf 'ALGO=zstd\nPERCENT=50\n' | sudo tee -a /etc/default/zramswap
sudo systemctl restart zramswap
sudo systemctl disable --now dphys-swapfile 2>/dev/null || true   # no swap file on the SD card
```

Cap the system journal (container logs are already capped by `compose.yaml`):

```sh
sudo mkdir -p /etc/systemd/journald.conf.d
printf '[Journal]\nSystemMaxUse=50M\n' | sudo tee /etc/systemd/journald.conf.d/size.conf
sudo systemctl restart systemd-journald
```

## 3. Start the server

```sh
mkdir -p ~/wa-readonly-mcp && cd ~/wa-readonly-mcp
curl -fsSLO https://raw.githubusercontent.com/bitterbit/wa-readonly-mcp/main/compose.yaml
echo 'WAMCP_IMAGE=ghcr.io/bitterbit/wa-readonly-mcp:latest' > .env
docker compose up -d
docker compose ps   # wait for "(healthy)"
```

No published image yet? Build it on your computer and copy it over (from a checkout of the repo):

```sh
docker buildx build --platform linux/arm64 -t wa-readonly-mcp:local --load .
docker save wa-readonly-mcp:local | ssh <user>@<pi-host>.local docker load
```

Then leave `WAMCP_IMAGE` out of `.env` (the default is `wa-readonly-mcp:local`).

Settings in `.env`: `WAMCP_MCP_PORT` (default 8080), `WAMCP_ADMIN_PORT` (default 8081), `WAMCP_MCP_BIND` (default `0.0.0.0`, i.e. the LAN), `WAMCP_ADMIN_BIND` (default `127.0.0.1`, the Pi only).

## 4. Pair and create a token

The admin UI listens on the Pi's `127.0.0.1` only. From your computer, open a tunnel:

```sh
ssh -L 8081:127.0.0.1:8081 <user>@<pi-host>.local
```

Then, in a browser on your computer, open <http://localhost:8081>.

On a home network you trust, you can skip the tunnel: set `WAMCP_ADMIN_BIND=0.0.0.0` in `.env`, run `docker compose up -d`, and open `http://<pi-host>.local:8081` from any device on the LAN. The admin is plain HTTP, so the password crosses your network unencrypted, and anyone on the LAN can reach the login page. The Cloudflare tunnel never publishes the admin either way.

In the admin:

1. Set the admin password (at least 12 characters).
2. **Pair:** on your phone, WhatsApp → Settings → Linked devices → Link a device, and scan the QR.
3. **Agents:** create an agent (e.g. `claude-code`, ceiling `known`). Copy the token; it's shown once.

## 5. Connect Claude Code on the LAN

```sh
claude mcp add --transport http whatsapp http://<pi-host>.local:8080/ \
  --header "Authorization: Bearer <token>"
```

Anyone on your LAN can reach port 8080, but every call needs a token. To keep it to the Pi itself, set `WAMCP_MCP_BIND=127.0.0.1` in `.env` and use an SSH tunnel for 8080 too.

## Everyday

- Logs: `docker compose logs -f`
- Update: `docker compose pull && docker compose up -d`
- Back up `/data` (it holds your WhatsApp session): [backup.md](backup.md)
