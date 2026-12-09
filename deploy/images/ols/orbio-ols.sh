#!/bin/bash
# Start-up for the Orbiopanel site runtime. Runs as the account's uid.
#
# Inputs (all written by the root agent, mounted read-only):
#   /etc/orbio/ols/httpd_config.conf, /etc/orbio/ols/vhosts/*.conf
#   /etc/orbio/ols/php-workers   one line per PHP version: "<84> <children>"
#   /etc/passwd, /etc/group      name the account uid "site" (OpenLiteSpeed
#                                refuses to start when its user has no name)
#
# PHP runs in LSAPI "detached" mode: this script starts one lsphp per version
# on a Unix socket and OpenLiteSpeed only connects to it. OpenLiteSpeed's own
# way of starting PHP goes through its CGI daemon, which needs root.
#
# If OpenLiteSpeed or any lsphp exits, everything is stopped and the container
# exits non-zero, so Docker's restart policy starts it again cleanly.
set -euo pipefail

R=/tmp/lsws
mkdir -p -m 0711 "$R/conf" "$R/logs" "$R/tmp" "$R/cgid" "$R/cachedata" \
  "$R/admin/conf" "$R/admin/logs" "$R/admin/tmp" /tmp/lshttpd/swap /tmp/lsphp
mkdir -p -m 0700 /home/site/logs /home/site/tmp /home/site/tmp/php-sessions

cp /usr/local/lsws/conf.dist/mime.properties "$R/conf/"
cp /usr/local/lsws/conf.dist/admin_config.conf "$R/admin/conf/"
: >"$R/admin/conf/htpasswd"
cp -R /etc/orbio/ols/. "$R/conf/"

pids=()
stop_all() {
  trap - TERM INT
  kill -TERM "${pids[@]}" 2>/dev/null || true
  wait || true
}
trap 'stop_all; exit 0' TERM INT

export PHP_INI_SCAN_DIR=":/etc/orbio/php.d"
while read -r ver children; do
  [[ -z "${ver:-}" ]] && continue
  if [[ ! "$ver" =~ ^[0-9]{2}$ || ! "$children" =~ ^[0-9]{1,3}$ ]]; then
    echo "orbio-ols: bad php-workers line: $ver $children" >&2
    exit 1
  fi
  bin="/usr/local/lsws/lsphp${ver}/bin/lsphp"
  if [[ ! -x "$bin" ]]; then
    echo "orbio-ols: PHP ${ver} is not in this image" >&2
    exit 1
  fi
  PHP_LSAPI_CHILDREN="$children" LSAPI_AVOID_FORK=200M "$bin" -b "/tmp/lsphp/${ver}.sock" \
    2>>/home/site/logs/php-error.log &
  pids+=($!)
done </etc/orbio/ols/php-workers

/usr/local/lsws/bin/openlitespeed -d &
pids+=($!)

set +e
wait -n
code=$?
echo "orbio-ols: a server process exited (status ${code}); restarting the container" >&2
stop_all
exit 1
