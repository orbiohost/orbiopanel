#!/usr/bin/env bash
# Configures Postfix, Dovecot and Rspamd (Ubuntu 24.04 packages) for the
# panel (PLAN §17). Run as root, once per server and again after changing it;
# the dev mail container runs it at build time, so both use one config.
#
#   MAIL_HOSTNAME=mail.example.com deploy/mail/setup.sh
#
# The agent writes everything that changes (domains, mailboxes, aliases,
# DKIM keys) under /etc/orbiopanel/mail; nothing here does.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
host="${MAIL_HOSTNAME:?set MAIL_HOSTNAME}"
[[ "$host" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] || { echo "MAIL_HOSTNAME is not a host name" >&2; exit 1; }
state=/etc/orbiopanel/mail

# vmail owns all mail. orbio-mail may read what the agent writes.
getent group vmail >/dev/null || groupadd --gid 5000 vmail
getent passwd vmail >/dev/null || useradd --uid 5000 --gid 5000 --home-dir /var/vmail --no-create-home --shell /usr/sbin/nologin vmail
getent group orbio-mail >/dev/null || groupadd --gid 5001 orbio-mail
usermod --append --groups orbio-mail _rspamd
usermod --append --groups redis _rspamd
install -d -o vmail -g vmail -m 0770 /var/vmail
install -d -o root -g orbio-mail -m 0750 "$state"

# --- Postfix ---------------------------------------------------------------
maps="texthash:$state/postfix"
postconf -e \
  "compatibility_level = 3.6" \
  "myhostname = $host" "mydestination = localhost" "mynetworks = 127.0.0.0/8 [::1]/128" \
  "inet_interfaces = all" "recipient_delimiter = +" "smtpd_banner = \$myhostname ESMTP" \
  "virtual_mailbox_domains = $maps/domains" "virtual_mailbox_maps = $maps/mailboxes" \
  "virtual_alias_maps = $maps/aliases" "virtual_transport = lmtp:unix:private/dovecot-lmtp" \
  "smtpd_sender_login_maps = $maps/senders" \
  "lmtp_destination_recipient_limit = 1" "message_size_limit = 52428800" "virtual_mailbox_limit = 0" \
  "disable_vrfy_command = yes" "smtpd_helo_required = yes" "strict_rfc821_envelopes = yes" \
  "smtpd_forbid_bare_newline = normalize" "smtpd_client_connection_rate_limit = 120" "smtpd_client_auth_rate_limit = 30" \
  "smtpd_relay_restrictions = reject_unauth_destination" \
  "smtpd_recipient_restrictions = reject_non_fqdn_recipient, reject_unauth_destination, check_policy_service unix:private/dovecot-quota" \
  "smtpd_sender_restrictions = reject_non_fqdn_sender" \
  "smtpd_sasl_type = dovecot" "smtpd_sasl_path = private/auth" "smtpd_sasl_auth_enable = no" \
  "smtpd_tls_security_level = may" "smtpd_tls_auth_only = yes" \
  "smtpd_tls_chain_files = /etc/orbiopanel/mail-tls/key.pem, /etc/orbiopanel/mail-tls/cert.pem" \
  "smtpd_tls_cert_file =" "smtpd_tls_key_file =" \
  "smtpd_tls_protocols = >=TLSv1.2" "smtpd_tls_mandatory_protocols = >=TLSv1.2" "smtp_tls_security_level = may" \
  "smtpd_milters = inet:127.0.0.1:11332" "non_smtpd_milters = inet:127.0.0.1:11332" \
  "milter_protocol = 6" "milter_default_action = tempfail" \
  "milter_mail_macros = i {mail_addr} {client_addr} {client_name} {auth_authen}"

# Sending mail: 465 (TLS) and 587 (STARTTLS), signed-in users only, and only
# with a sender address that is theirs. Port 25 never offers a login.
submission() {
  local svc=$1 name=$2
  shift 2
  postconf -M "$svc/inet=$svc inet n - y - - smtpd"
  postconf -P "$svc/inet/syslog_name=postfix/$name" "$svc/inet/smtpd_sasl_auth_enable=yes" \
    "$svc/inet/smtpd_client_restrictions=permit_sasl_authenticated,reject" \
    "$svc/inet/smtpd_sender_restrictions=reject_non_fqdn_sender,reject_sender_login_mismatch" \
    "$svc/inet/smtpd_relay_restrictions=permit_sasl_authenticated,reject" \
    "$svc/inet/smtpd_recipient_restrictions=reject_non_fqdn_recipient,permit_sasl_authenticated,reject" \
    "$svc/inet/smtpd_recipient_limit=100" "$@"
}
submission 587 submission "587/inet/smtpd_tls_security_level=encrypt"
submission 465 submissions "465/inet/smtpd_tls_wrappermode=yes"

# --- Dovecot ---------------------------------------------------------------
install -m 0644 "$here/dovecot.conf" /etc/dovecot/dovecot.conf
install -d -m 0755 /etc/dovecot/orbio
install -m 0644 "$here/spam-to-junk.sieve" /etc/dovecot/orbio/spam-to-junk.sieve
sievec /etc/dovecot/orbio/spam-to-junk.sieve

# --- Rspamd and its Redis ----------------------------------------------------
install -d /etc/rspamd/local.d
install -m 0644 "$here"/rspamd/* /etc/rspamd/local.d/
install -m 0644 "$here/rspamd.local.lua" /etc/rspamd/rspamd.local.lua
install -m 0640 -o redis -g redis "$here/redis.conf" /etc/redis/redis.conf
