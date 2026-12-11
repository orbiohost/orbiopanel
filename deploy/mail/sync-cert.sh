#!/bin/bash
# Copies the certificate Caddy keeps for the mail host name to the mail
# server, and reloads Postfix and Dovecot if it changed. Run as root by
# orbiopanel-mail-cert.timer. Does nothing until Caddy has a certificate.
set -euo pipefail
host="${ORBIO_MAIL_HOSTNAME:?set ORBIO_MAIL_HOSTNAME}"
[[ "$host" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] || { echo "ORBIO_MAIL_HOSTNAME is not a host name" >&2; exit 1; }
store="${CADDY_CERTS:-/var/lib/caddy/.local/share/caddy/certificates}"
out="${MAIL_TLS:-/etc/orbiopanel/mail-tls}"

# One folder per certificate authority; take the one that is valid longest.
best="" best_end=0
for crt in "$store"/*/"$host/$host.crt"; do
  key="${crt%.crt}.key"
  [ -f "$crt" ] && [ -f "$key" ] || continue
  end=$(date -d "$(openssl x509 -in "$crt" -noout -enddate | cut -d= -f2)" +%s) || continue
  if [ "$end" -gt "$best_end" ]; then best=$crt best_end=$end; fi
done
if [ -z "$best" ]; then
  echo "Caddy has no certificate for $host yet"
  exit 0
fi
if [ "$best_end" -le "$(date +%s)" ]; then
  echo "Caddy's certificate for $host has expired" >&2
  exit 1
fi

umask 077
mkdir -p "$out"
new=$(mktemp -d "$out/.new.XXXXXX")
trap 'rm -rf "$new"' EXIT
cp "$best" "$new/cert.pem"
cp "${best%.crt}.key" "$new/key.pem"
# Caddy may be writing a renewed pair right now: never install a mixed one.
if [ "$(openssl x509 -in "$new/cert.pem" -noout -pubkey)" != "$(openssl pkey -in "$new/key.pem" -pubout)" ]; then
  echo "certificate and key do not belong together; trying again next time" >&2
  exit 1
fi
if cmp -s "$new/cert.pem" "$out/cert.pem" && cmp -s "$new/key.pem" "$out/key.pem"; then
  exit 0
fi
mv -f "$new/key.pem" "$out/key.pem"
mv -f "$new/cert.pem" "$out/cert.pem"
echo "installed a new certificate for $host"
# Not running yet, on a new server: start them now that they have one.
systemctl reload-or-restart postfix dovecot
