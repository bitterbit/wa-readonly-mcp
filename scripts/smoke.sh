#!/usr/bin/env bash
# End-to-end smoke test on synthetic fixtures: start the server in replay mode, create two
# agents, call every MCP tool over streamable HTTP (cmd/smoke), check nothing leaks.
# Owned by the mcp agent (wave 1); the events agent adds the webhook ping step (wave 2).
set -euo pipefail
cd "$(dirname "$0")/.."

bin=bin/wa-readonly-mcp
tmp=$(mktemp -d)
pid=
recv=
cleanup() {
  [[ -n "$recv" ]] && kill "$recv" 2>/dev/null && wait "$recv" 2>/dev/null
  [[ -n "$pid" ]] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null
  rm -rf "$tmp"
}
trap cleanup EXIT

# 1. Build, and start the server on free local ports (webhook delays divided by 30).
go build -o "$bin" ./cmd/wa-readonly-mcp
go build -o "$tmp/smoke" ./cmd/smoke
free_port() {
  local p=$1
  while nc -z 127.0.0.1 "$p" 2>/dev/null; do p=$((p + 1)); done
  echo "$p"
}
mcp_port=$(free_port 18080)
admin_port=$(free_port $((mcp_port + 1)))
url="http://127.0.0.1:$mcp_port/"
"$bin" serve -replay fixtures/synthetic.json -data "$tmp" -mcp "127.0.0.1:$mcp_port" -admin "127.0.0.1:$admin_port" -ping-speedup 30 2>"$tmp/server.log" &
pid=$!
for _ in $(seq 50); do
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$url" || true)
  [[ "$code" == 401 ]] && break
  sleep 0.1
done
if [[ "$code" != 401 ]]; then
  echo "smoke: server didn't come up (last status $code)"; cat "$tmp/server.log"; exit 1
fi
echo "smoke: server up on $url"

# 2. Two agents: a broad one (ceiling unknown) and a known one.
broad=$("$bin" token -replay -data "$tmp" -name smoke-broad -min-tier unknown 2>/dev/null)
known=$("$bin" token -replay -data "$tmp" -name smoke-known -min-tier known 2>/dev/null)

# 3-5. Every tool as the broad agent; no SPAMCANARY anywhere; the known agent's ceiling holds.
"$tmp/smoke" ${SMOKE_VERBOSE:+-v} -url "$url" -broad "$broad" -known "$known"

# 6. Webhooks: a local receiver, an agent with a webhook; the inner chat's immediate ping must
#    arrive signed and without SPAMCANARY (cmd/smoke -receive checks every delivery).
hook_port=$(free_port $((admin_port + 1)))
secret="smoke-secret-$RANDOM$RANDOM"
"$tmp/smoke" ${SMOKE_VERBOSE:+-v} -receive "127.0.0.1:$hook_port" -secret "$secret" -timeout 30s &
recv=$!
for _ in $(seq 50); do nc -z 127.0.0.1 "$hook_port" 2>/dev/null && break; sleep 0.1; done
"$bin" token -replay -data "$tmp" -name smoke-hook -min-tier unknown \
  -webhook "http://127.0.0.1:$hook_port/" -webhook-secret "$secret" >/dev/null 2>&1
if ! wait "$recv"; then
  recv=; echo "smoke: webhook step failed"; cat "$tmp/server.log"; exit 1
fi
recv=

echo "smoke: ok"
