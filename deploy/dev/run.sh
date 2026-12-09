#!/usr/bin/env bash
# Starts the whole panel for development, in one terminal:
#   agent (as YOU, not root: Phase 0 commands only read /proc),
#   API, worker, Next.js dev server and the dev proxy on http://localhost:8080.
# Ctrl+C stops everything. Needs `make dev-env dev-up migrate` first.
# ORBIO_WEB_MODE=prod serves a production build of the web app instead of
# `next dev`, so the strict production CSP applies (CI e2e uses this).
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
# shellcheck disable=SC1091
. deploy/dev/env.sh

mkdir -p bin "$ORBIO_RUN_DIR"
chmod 0750 "$ORBIO_RUN_DIR"
echo "Building Go binaries..."
go build -o bin/orbiopanel-api ./apps/api/cmd/orbiopanel-api
go build -o bin/orbiopanel-agent ./apps/agent/cmd/orbiopanel-agent
go build -o bin/devproxy ./apps/api/cmd/devproxy

pids=()
cleanup() {
  trap - INT TERM EXIT
  echo "Stopping..."
  kill "${pids[@]}" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup INT TERM EXIT

start() {
  local name=$1
  shift
  ("$@" 2>&1 | sed -u "s/^/[$name] /") &
  pids+=($!)
}

start agent bin/orbiopanel-agent --socket "$ORBIO_AGENT_SOCKET" --api-user "$(id -un)" --socket-group "$(id -gn)"
sleep 0.5
start api bin/orbiopanel-api serve
start worker bin/orbiopanel-api worker
if [ "${ORBIO_WEB_MODE:-dev}" = prod ]; then
  echo "Building the web app..."
  pnpm --filter @orbiopanel/web build
  start web pnpm --filter @orbiopanel/web start
else
  start web pnpm --filter @orbiopanel/web dev
fi
start proxy bin/devproxy

echo "Orbiopanel dev: http://localhost:8080  (mail: http://localhost:8025)"
wait -n
