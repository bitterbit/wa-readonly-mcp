# Back up /data

Everything lives in the `wa-readonly-mcp_data` volume, mounted at `/data`:

| File | What | Sensitive? |
|---|---|---|
| `wa.db` | The WhatsApp session: this linked device's keys | **Yes. Anyone with it can act as your device and read and send as you.** |
| `app.db` | Messages, trust tiers, agents (tokens stored hashed), webhooks and their secrets, the audit log, the admin password hash | Yes: your chats |
| `*.db-wal`, `*.db-shm` | SQLite journals; empty after a clean stop | |
| `replay.db` | Only with `serve -replay` (synthetic data) | No |

Files are mode 0600 and owned by the container's non-root user (uid 65532). Always encrypt a backup; the examples use [age](https://age-encryption.org) (`sudo apt install age`).

## Back up

From the directory with `compose.yaml`:

```sh
docker compose stop
docker run --rm -v wa-readonly-mcp_data:/data:ro busybox tar -C /data -cf - . \
  | age -p > wa-data-$(date +%F).tar.age
docker compose start
```

`age -p` asks for a passphrase. To encrypt to a key instead: `age -R ~/.ssh/id_ed25519.pub`. Copy the `.age` file off the machine.

## Restore

On the same or a new machine, with `compose.yaml` and `.env` in place:

```sh
docker compose down        # a new machine: `docker compose create` instead, which creates the volume
age -d wa-data-2026-01-31.tar.age \
  | docker run --rm -i -v wa-readonly-mcp_data:/data busybox \
      sh -c 'rm -rf /data/* && tar -C /data -xf - && chown -R 65532:65532 /data'
docker compose up -d
```

**Never run two servers with the same `wa.db` at once.** Stop the old one before starting the restored one. If the session no longer works, unlink the device on your phone and pair again from the admin UI; `app.db` keeps your history and settings.
