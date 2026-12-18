#!/usr/bin/env bash
# End-to-end smoke test on synthetic fixtures: start the server in replay mode, create two
# agents, call every MCP tool over streamable HTTP (cmd/smoke), check nothing leaks.
# Owned by the mcp agent (wave 1); the events agent adds the webhook ping step (wave 2).
set -euo pipefail
cd "$(dirname "$0")/.."

bin=bin/wa-readonly-mcp
tmp=$(mktemp -d)
pid=
cleanup() {
  [[ -n "$pid" ]] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null
  rm -rf "$tmp"
}
trap cleanup EXIT

# 1. Build, and start the server on free local ports.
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
"$bin" serve -replay fixtures/synthetic.json -data "$tmp" -mcp "127.0.0.1:$mcp_port" -admin "127.0.0.1:$admin_port" 2>"$tmp/server.log" &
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

# 6. Webhooks (wave 2, events agent): set a webhook on an agent, trigger a ping, check its body here.

echo "smoke: ok"
