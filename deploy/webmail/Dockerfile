# Webmail for the panel's mail server (PLAN §17, P4-D9): Roundcube from the
# project's own image, with our configuration. Build context: deploy/webmail.
#
# The base image copies its code into the web root at every start, writable by
# the web server. Here the code is put there once and belongs to root, so the
# container can run read-only and Roundcube cannot change itself.
FROM roundcube/roundcubemail:1.7.7-apache-nonroot@sha256:4f4363002b21da091675ba63e50963f2b706051218c76baf4ebd7e0c37e93e78
USER root
RUN cp -r /usr/src/roundcubemail/. /var/www/html/ \
  && rm -f /var/www/html/public_html/installer.php \
  && chown -R root:root /var/www/html \
  && install -d -o 33 -g 33 -m 0700 /var/roundcube/db
COPY config.inc.php /var/www/html/config/config.inc.php
COPY plugin/ /var/www/html/plugins/orbiopanel/
# Read last, after the base image's own settings.
COPY php.ini /usr/local/etc/php/conf.d/zz-orbiopanel.ini
COPY --chmod=0755 entrypoint.sh /entrypoint.sh
COPY forget.php /opt/orbiopanel/forget.php
RUN echo "ServerName localhost" > /etc/apache2/conf-enabled/orbiopanel.conf \
  && chmod -R a+rX,go-w /var/www/html /opt/orbiopanel
USER 33:33
ENTRYPOINT ["/entrypoint.sh"]
CMD ["apache2-foreground"]
# A static file: the sign-in page would start a session each time.
HEALTHCHECK --interval=10s --timeout=5s --retries=12 CMD ["curl", "-fsS", "-o", "/dev/null", "http://127.0.0.1:8000/static.php/skins/elastic/images/logo.svg"]
