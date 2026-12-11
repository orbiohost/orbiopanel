#!/bin/sh
# Creates or updates the database, then starts the web server.
set -eu
umask 077
: "${WEBMAIL_HOST:?set WEBMAIL_HOST}" "${WEBMAIL_KEY:?set WEBMAIL_KEY}"
cd /var/www/html
bin/initdb.sh --dir=SQL --update
exec "$@"
