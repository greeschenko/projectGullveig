#!/usr/bin/env bash
# Fast end-to-end smoke check against the offline webdemo server.
set -euo pipefail
cd "$(dirname "$0")/.."
PORT="${SMOKE_PORT:-18199}"
TOKEN="smoke-token"
BIN="$(mktemp -t gullveig-webdemo.XXXXXX)"
LOG="$(mktemp -t gullveig-smoke.XXXXXX.log)"
BODY="$(mktemp -t gullveig-smoke.XXXXXX.body)"
cleanup() {
  if [[ -n "${PID:-}" ]]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi
  rm -f "$BIN" "$LOG" "$BODY"
}
trap cleanup EXIT

go build -o "$BIN" ./cmd/webdemo
"$BIN" -addr "127.0.0.1:${PORT}" -token "$TOKEN" >"$LOG" 2>&1 &
PID=$!
for _ in $(seq 1 40); do
  if curl -fsS "http://127.0.0.1:${PORT}/health" -H "Authorization: Bearer ${TOKEN}" >/dev/null 2>&1; then break; fi
  sleep 0.2
done
check() {
  local path="$1" pattern="$2"
  curl -fsS -H "Authorization: Bearer ${TOKEN}" "http://127.0.0.1:${PORT}${path}" -o "$BODY"
  grep -q "$pattern" "$BODY"
}
check /health '"ok"'
check /symbols 'ETHUSDT'
check /budget 'baseBalances'
check / 'Gullveig'
check /api/symbols 'BTCUSDT'
check /api/export/trades.csv 'BotID'
echo "smoke OK: build, auth, health, symbols, budget, overview, CSV export"
