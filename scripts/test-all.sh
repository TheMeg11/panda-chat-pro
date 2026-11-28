#!/usr/bin/env bash
# End-to-end tests against a real server binary. Each suite gets a fresh DATA_DIR.
#   ./scripts/test-all.sh            (builds web + server first)
#   SKIP_BUILD=1 ./scripts/test-all.sh
#   SKIP_SLOW=1  ./scripts/test-all.sh   (skips the attachment suite)
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT=$PWD
BIN=${PC_BIN:-$ROOT/.cache/pandachat-test}
PORT=${PC_TEST_PORT:-8097}
export PC_BASE="http://127.0.0.1:$PORT" PC_ADMIN_PATH=control-panel-test PC_ADMIN_PASSWORD=admin-pass-123

if [ -z "${SKIP_BUILD:-}" ]; then
  (cd web && npm run build)
  mkdir -p "$(dirname "$BIN")"
  (cd server && go vet . && go test ./... && go build -o "$BIN" .)
fi

fail=0
# Functional suites create many accounts from one IP and test media in
# general, so they run with relaxed sign-up limits and MEDIA_POLICY=all.
# guard-test.mjs (below) runs with the strict production defaults instead.
RELAXED="POW_BITS=8 REGISTER_MIN_SECONDS=0 REGISTER_IP_HOURLY=10000 REGISTER_IP_DAILY=10000 REGISTER_SUBNET_HOURLY=10000 REGISTER_GLOBAL_HOURLY=0 MEDIA_POLICY=all"
run() { # name, command...
  local name=$1; shift
  local data; data=$(mktemp -d)
  env ${PC_ENV-$RELAXED} DATA_DIR=$data PORT=$PORT ADMIN_PATH=$PC_ADMIN_PATH ADMIN_USERNAME=admin ADMIN_PASSWORD=$PC_ADMIN_PASSWORD "$BIN" >"$data/server.log" 2>&1 &
  local pid=$!
  for _ in $(seq 50); do curl -fs "$PC_BASE/api/health" >/dev/null 2>&1 && break; sleep 0.1; done
  echo "=== $name"
  if ! "$@"; then fail=1; echo "--- server log:"; tail -20 "$data/server.log"; fi
  kill $pid 2>/dev/null; wait $pid 2>/dev/null || true
  rm -rf "$data"
}
run "HTTP API smoke"     python3 scripts/smoke.py
run "Realtime + avatars" node scripts/realtime-test.mjs
run "v2 → v3 migration"  node scripts/v2-import-test.mjs
PC_ENV="" run "Sign-up guard + VIP media (production defaults)" node scripts/guard-test.mjs
[ -z "${SKIP_SLOW:-}" ] && run "Attachments (≈3 min, real rate limits)" node scripts/media-test.mjs
[ $fail = 0 ] && echo "ALL SUITES PASSED" || { echo "SOME SUITES FAILED"; exit 1; }
