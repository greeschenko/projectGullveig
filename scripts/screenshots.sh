#!/usr/bin/env bash
# Regenerate README screenshots from the offline webdemo with rich demo seeds.
set -euo pipefail
cd "$(dirname "$0")/.."
PORT="${SHOT_PORT:-18095}"
TOKEN="shots"
BIN="$(mktemp -t gullveig-webdemo-shots.XXXXXX)"
LOG="$(mktemp -t gullveig-webdemo-shots.XXXXXX.log)"
cleanup() {
  if [[ -n "${PID:-}" ]]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi
  rm -f "$BIN" "$LOG"
}
trap cleanup EXIT

go build -o "$BIN" ./cmd/webdemo
"$BIN" -addr "127.0.0.1:${PORT}" -token "$TOKEN" -screenshots >"$LOG" 2>&1 &
PID=$!
for _ in $(seq 1 50); do
  if curl -fsS "http://127.0.0.1:${PORT}/health" -H "Authorization: Bearer ${TOKEN}" >/dev/null 2>&1; then break; fi
  sleep 0.2
done
(cd e2e && SHOT_URL="http://127.0.0.1:${PORT}" SHOT_TOKEN="$TOKEN" node capture-screenshots.cjs ../docs/screenshots)
