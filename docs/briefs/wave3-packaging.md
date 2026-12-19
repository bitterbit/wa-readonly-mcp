# Brief: packaging (wave 3)

You make the server easy to run on a Raspberry Pi 3 B+ (64-bit OS, 908 MB RAM) or a small VPS: one multi-arch image, one compose file, short guides.

## You own

- `Dockerfile`, `.dockerignore`, `compose.yaml`, `deploy/**`, `.github/workflows/release.yml`.
- `docs/` guides (new files) and the "Run it" section of `README.md`.
- In `cmd/wa-readonly-mcp/main.go`, only:
  - environment-variable defaults for the existing `serve` flags (`WAMCP_DATA`, `WAMCP_MCP_ADDR`, `WAMCP_ADMIN_ADDR`); flags still win
  - a `healthcheck` subcommand that GETs the admin address's `/healthz` and exits 0 or 1
- **Don't edit** `internal/**` (the admin serves an unauthenticated `GET /healthz` → `ok`), `scripts/check-readonly.sh`, `Makefile` targets other than adding `docker`, or `.github/workflows/ci.yml`.

## Read first

- `PLAN.md` sections "Bottom line", "Read-only, concretely", "Admin UI", phase 5 under "Phases", and "Risks"
- `cmd/wa-readonly-mcp/main.go`
- `Makefile`
- `.gitignore`

## What to build

- **Dockerfile:** multi-stage. `golang:1.26` builds with `CGO_ENABLED=0` (SQLite is pure Go). The final image is `gcr.io/distroless/static-debian12:nonroot` or similar and runs as non-root. `/data` is a volume, and files there are created 0600 (the binary already does that). `-trimpath -ldflags "-s -w -X main.version=..."`. Target: under 40 MB.
- **compose.yaml:**
  - one service and a named volume (or a `./data` bind mount) at `/data`, `restart: unless-stopped`
  - MCP published on a host port set by an env var, default `8080`
  - admin published **only on `127.0.0.1`**, default `8081`; inside the container the admin listens on `0.0.0.0:8081`, so publishing it to the host's loopback keeps it local
  - log rotation (`max-size` / `max-file`), a memory limit of about 256 MB, and the healthcheck
- **`.github/workflows/release.yml`:** on a `v*` tag, buildx for `linux/amd64,linux/arm64` and push to GHCR (`ghcr.io/${{ github.repository }}`). It can't be tested here; keep it standard.
- **Guides, each short, copy-pasteable, one page:**
  - `docs/raspberry-pi.md`: Pi OS Lite 64-bit, Docker install, zram, journald/log caps, `docker compose up -d`, open the admin over an SSH tunnel or on the Pi's localhost, scan the QR, create an agent token, connect Claude Code on the LAN
  - `docs/vps.md`: same, and the admin is reached **only** via `ssh -L 8081:127.0.0.1:8081`; the MCP stays unexposed until phase 6 (tunnel + OAuth), so for now access it over SSH or WireGuard/Tailscale
  - `docs/backup.md`: what's in `/data`; `wa.db` is the WhatsApp session (anyone with it can act as you); stop, copy, encrypt (e.g. `age`), restore
- `make docker` builds the local image.

## Acceptance

1. `docker buildx build --platform linux/arm64,linux/amd64 .` succeeds; if the local Docker can't do multi-arch, build each platform separately or explain. Report the image size.
2. With the local image, `docker compose` (or `docker run`) in **replay mode**:
   - a compose override or `command:` with `serve -replay /app/fixtures/synthetic.json`; copy `fixtures/` into the image only for this, or mount it
   - the MCP returns 401 without a token
   - the admin answers on `127.0.0.1` only
   - the healthcheck turns healthy

   Use non-default host ports (18xxx), because 8080 is busy on this machine. Stop and remove everything you started.
3. **Never run the image against real WhatsApp** (no `serve` without `-replay`).
4. `go build ./...`, `go vet ./...`, `gofmt -l .` and `./scripts/check-readonly.sh` are clean.

## Done

Commit on your branch. Final message: what you built, image size, acceptance results, deviations, open risks, and the exact steps the admin runs on the Pi.
