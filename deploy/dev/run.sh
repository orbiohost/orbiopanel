#!/usr/bin/env bash
# Starts the whole panel for development, in one terminal:
#   agent (as root through sudo, confined to /srv/orbiopanel-dev; set
#   ORBIO_AGENT_USER_MODE=1 to run it as you for UI-only work),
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
[ -x bin/caddy ] || make --no-print-directory bin/caddy

pids=()
# Each service runs inside a subshell (for the log prefix), so killing the
# subshell alone would leave the service running and holding its port.
# Kill every descendant, deepest first. For the root agent, the kill on sudo
# is what counts: sudo passes the signal on to the agent.
killtree() {
  local child
  for child in $(pgrep -P "$1" || true); do killtree "$child"; done
  kill "$1" 2>/dev/null || true
}
cleanup() {
  trap - INT TERM EXIT
  echo "Stopping..."
  for p in "${pids[@]}"; do killtree "$p"; done
  wait 2>/dev/null || true
}
trap cleanup INT TERM EXIT

start() {
  local name=$1
  shift
  ("$@" 2>&1 | sed -u "s/^/[$name] /") &
  pids+=($!)
}

agent_args=(--socket "$ORBIO_AGENT_SOCKET" --api-user "$(id -un)" --socket-group "$(id -gn)")
if [ "${ORBIO_AGENT_USER_MODE:-0}" = 1 ]; then
  # UI-only work: the agent runs as you, and hosting-account commands refuse
  # with "agent_not_root".
  start agent bin/orbiopanel-agent "${agent_args[@]}"
else
  # Hosting accounts create real Linux users, so the dev agent runs as root,
  # confined to /srv/orbiopanel-dev (PLAN.md P1-D15).
  if ! sudo -n true 2>/dev/null; then
    echo "The agent needs root for hosting accounts; sudo will ask for your password."
    sudo -v
  fi
  # Account containers use the site image from `make images` (override with
  # ORBIO_OLS_IMAGE); their server config lives under /srv/orbiopanel-dev/runtime.
  # Caddy (bin/caddy, run as you) serves the sites on 127.0.0.1:8480/8443 with
  # certificates from the Pebble container; the agent writes its config to
  # /srv/orbiopanel-dev/edge and loads it through the admin socket.
  edge_args=(--edge-dir /srv/orbiopanel-dev/edge --caddy-admin-socket "$ORBIO_RUN_DIR/caddy-admin.sock"
    --caddy-group "$(id -gn)" --edge-http-addr 127.0.0.1:8480 --edge-https-addr 127.0.0.1:8443
    --acme-ca https://localhost:14000/dir --acme-ca-root "$ORBIO_RUN_DIR/pebble-ca.pem")
  pebble=$(docker compose -f deploy/compose.dev.yaml --env-file deploy/dev/.env ps -q pebble)
  if [ -z "$pebble" ]; then
    echo "The Pebble test CA is not running: run make dev-up" >&2
    exit 1
  fi
  docker cp -q "$pebble:/test/certs/pebble.minica.pem" "$ORBIO_RUN_DIR/pebble-ca.pem"
  start agent sudo bin/orbiopanel-agent "${agent_args[@]}" --accounts-root /srv/orbiopanel-dev/accounts \
    --runtime-root /srv/orbiopanel-dev/runtime --ols-image "${ORBIO_OLS_IMAGE:-orbiopanel/ols:dev}" \
    --node-image "${ORBIO_NODE_IMAGE:-orbiopanel/node:dev}" \
    --python-image "${ORBIO_PYTHON_IMAGE:-orbiopanel/python:dev}" \
    --ruby-image "${ORBIO_RUBY_IMAGE:-orbiopanel/ruby:dev}" "${edge_args[@]}" \
    --mariadb-socket /srv/orbiopanel-dev/mariadb/mysqld.sock \
    --backup-image "${ORBIO_BACKUP_IMAGE:-restic/restic:0.19.1@sha256:136600b6ff6843d61d355f7f71f460a166429f35de6fd11b568fece3c9a4d510}" \
    --backup-root /srv/orbiopanel-dev/backups --backup-allow-http \
    --firewall "${ORBIO_FIREWALL:-container:orbiopanel-dev-fw-1}" \
    --crowdsec "${ORBIO_CROWDSEC:-container:orbiopanel-dev-crowdsec-1}" \
    --mail "${ORBIO_MAIL:-container:orbiopanel-dev-mail-1}" \
    --mail-dir /srv/orbiopanel-dev/mail/config --mail-root /srv/orbiopanel-dev/mail/vmail \
    --disk-quota host \
    --mail-host "$ORBIO_MAIL_HOSTNAME" --webmail 127.0.0.1:8083 --webmail-container orbiopanel-dev-webmail-1 \
    --malware-image "${ORBIO_MALWARE_IMAGE:-clamav/clamav:stable@sha256:cc5dfc094ba3afcec914ce00a860e9263d24ac6625131fc69c943cdd2bae5f56}"
  for _ in $(seq 1 50); do [ -r /srv/orbiopanel-dev/edge/caddy.json ] && break; sleep 0.1; done
  # Caddy keeps its certificates and ACME account under deploy/dev/run/caddy.
  start caddy env XDG_DATA_HOME="$ORBIO_RUN_DIR/caddy/data" XDG_CONFIG_HOME="$ORBIO_RUN_DIR/caddy/config" \
    bin/caddy run --config /srv/orbiopanel-dev/edge/caddy.json
fi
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

echo "Orbiopanel dev: http://localhost:8080  (mail: http://localhost:8025, sites: https://127.0.0.1:8443 by SNI)"
wait -n
