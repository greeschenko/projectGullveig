#!/usr/bin/env bash
# Copy the SQLite state DB (and chat session file if present) to backups/.
set -euo pipefail
cd "$(dirname "$0")/.."
TS="$(date -u +%Y%m%d-%H%M%S)"
mkdir -p backups
[[ -f gullveig.db ]] && cp gullveig.db "backups/gullveig-${TS}.db"
[[ -f .gullveig-chat/.gullveig-session.json ]] && cp .gullveig-chat/.gullveig-session.json "backups/chat-session-${TS}.json"
echo "Backup written to backups/ (${TS})"
