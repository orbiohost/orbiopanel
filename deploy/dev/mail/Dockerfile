# Development mail server: the packages a production server installs from
# Ubuntu, configured by the same deploy/mail/setup.sh. Build context: deploy/.
FROM ubuntu:24.04
RUN echo "postfix postfix/main_mailer_type select Internet Site" | debconf-set-selections \
  && echo "postfix postfix/mailname string mail.orbiopanel.test" | debconf-set-selections \
  && apt-get update \
  && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    ca-certificates curl dovecot-imapd dovecot-lmtpd dovecot-sieve openssl postfix redis-server rspamd \
  && rm -rf /var/lib/apt/lists/*
COPY mail /opt/mail
RUN MAIL_HOSTNAME=mail.orbiopanel.test /opt/mail/setup.sh
# No syslog in here: sign-ins show up in `docker logs`.
RUN echo "log_path = /dev/stderr" >> /etc/dovecot/dovecot.conf
COPY dev/mail/rspamd-dev/ /etc/rspamd/override.d/
COPY dev/mail/entrypoint.sh /entrypoint.sh
ENTRYPOINT ["/entrypoint.sh"]
