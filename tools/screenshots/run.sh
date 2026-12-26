#!/usr/bin/env bash
# One-command visual verification: seed a throwaway DB, run the app in
# dev mode, screenshot every screen, stop the app. See docs/verification.md.
set -euo pipefail
cd "$(dirname "$0")/../.."

PORT="${FF_PORT:-18080}"
DB="$(mktemp -u /tmp/ff-dev-XXXXXX.db)"
export FF_BASE_URL="http://127.0.0.1:${PORT}"
export FF_OUT_DIR="${FF_OUT_DIR:-$PWD/tools/screenshots/output}"

cleanup() { kill "${SERVER_PID:-}" 2>/dev/null || true; rm -f "$DB"; }
trap cleanup EXIT

go run ./cmd/devseed "$DB"
# Build a real binary: killing `go run` would orphan the server child.
BIN="$(mktemp -u /tmp/ff-dev-server-XXXXXX)"
go build -o "$BIN" .
FF_DEV_MODE=1 DB_PATH="$DB" PORT="$PORT" SEED_FILE=no-such-seed-file.json \
  "$BIN" >/tmp/ff-dev-server.log 2>&1 &
SERVER_PID=$!

for _ in $(seq 1 50); do
  curl -sf "$FF_BASE_URL/health" >/dev/null && break
  sleep 0.4
done
curl -sf "$FF_BASE_URL/health" >/dev/null || { cat /tmp/ff-dev-server.log; exit 1; }

cd tools/screenshots
[ -d node_modules ] || npm install --no-audit --no-fund
node screenshots.mjs
