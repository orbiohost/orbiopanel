#!/usr/bin/env bash
# Source this to get the ORBIO_* variables for local development:
#   . deploy/dev/env.sh
# Values come from deploy/dev/.env (see make-env.sh). Nothing secret is
# hard-coded here.
_orbio_dev_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ ! -f "$_orbio_dev_dir/.env" ]]; then
  echo "deploy/dev/.env is missing: run make dev-env" >&2
  return 1 2>/dev/null || exit 1
fi
set -a
# shellcheck disable=SC1091
. "$_orbio_dev_dir/.env"
set +a

export ORBIO_DEV=true
export ORBIO_PUBLIC_URL=http://localhost:8080
export ORBIO_LISTEN_ADDR=127.0.0.1:8081
export ORBIO_DATABASE_URL="postgres://orbio_app:${ORBIO_APP_PASSWORD}@127.0.0.1:5432/orbiopanel?sslmode=disable"
export ORBIO_MIGRATE_DATABASE_URL="postgres://orbio_migrate:${ORBIO_MIGRATE_PASSWORD}@127.0.0.1:5432/orbiopanel?sslmode=disable"
export ORBIO_REDIS_URL="redis://:${REDIS_PASSWORD}@127.0.0.1:6379/0"
export ORBIO_MASTER_KEY_FILE="$_orbio_dev_dir/master.key"
export ORBIO_RUN_DIR="$_orbio_dev_dir/run"
export ORBIO_AGENT_SOCKET="$ORBIO_RUN_DIR/agent.sock"
export ORBIO_SMTP_ADDR=127.0.0.1:1025
export ORBIO_SMTP_FROM="Orbiopanel Dev <no-reply@localhost>"
export ORBIO_SMTP_REQUIRE_TLS=false
export ORBIO_API_INTERNAL_URL=http://127.0.0.1:8081
# Sites: Caddy listens on 127.0.0.1:8480 (HTTP) and :8443 (HTTPS), with
# certificates from the Pebble test CA; the dev DNS server says every name
# points to 127.0.0.1, which is "this server".
export ORBIO_SERVER_IPS=127.0.0.1,::1
export ORBIO_DNS_RESOLVER=127.0.0.1:8053
export ORBIO_EDGE_TLS_ADDR=127.0.0.1:8443
# DNS hosting (Phase 3): the dev PowerDNS's API, and made-up name servers.
export ORBIO_PDNS_URL=http://127.0.0.1:8082
export ORBIO_PDNS_API_KEY_FILE="$_orbio_dev_dir/pdns-api.key"
export ORBIO_DNS_NAMESERVERS=ns1.orbiopanel.test,ns2.orbiopanel.test
# Mail (Phase 4): the dev mail container's name.
export ORBIO_MAIL_HOSTNAME=mail.orbiopanel.test
# Webmail: straight to its container, as browsers cannot resolve .test names.
export ORBIO_WEBMAIL_URL=http://localhost:8083/
unset _orbio_dev_dir
