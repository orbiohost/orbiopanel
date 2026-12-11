#!/bin/bash
# Development only: runs the mail services in one container. All mail for
# domains this server does not host goes to Mailpit, never to the internet.
set -euo pipefail
postconf -e "relayhost = [mailpit]:1025" "smtp_dns_support_level = disabled" "smtp_tls_security_level = none" \
  "smtp_host_lookup = native" "maillog_file = /dev/stdout"
tls=/etc/orbiopanel/mail-tls
if [ ! -e "$tls/key.pem" ]; then
  mkdir -p "$tls"
  (umask 077 && openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
    -subj /CN=mail.orbiopanel.test -addext subjectAltName=DNS:mail.orbiopanel.test \
    -keyout "$tls/key.pem" -out "$tls/cert.pem")
fi
chmod 0644 "$tls/cert.pem" # the webmail container checks it
# Until the agent has written its files: no domains, no mailboxes.
m=/etc/orbiopanel/mail
mkdir -p $m/postfix $m/dovecot $m/rspamd
for f in postfix/domains postfix/mailboxes postfix/aliases postfix/senders dovecot/passdb dovecot/userdb rspamd/senders.map rspamd/selectors.map rspamd/keys.map; do
  [ -e "$m/$f" ] || : > "$m/$f"
done
chown root:root /var/vmail && chmod 0711 /var/vmail
mkdir -p /run/redis /run/rspamd && chown redis:redis /run/redis && chown _rspamd:_rspamd /run/rspamd
setpriv --reuid redis --regid redis --init-groups redis-server /etc/redis/redis.conf --daemonize no --logfile "" &
until [ -S /run/redis/rspamd.sock ]; do sleep 0.1; done
rspamd -f -u _rspamd -g _rspamd &
dovecot -F &
/usr/lib/postfix/configure-instance.sh - # resolv.conf and friends into the chroot
postfix start-fg &
# One service gone: stop, and let Docker restart the container.
wait -n
