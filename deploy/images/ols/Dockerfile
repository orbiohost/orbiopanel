# Orbiopanel site runtime: OpenLiteSpeed + every supported lsphp version.
# One container of this image runs per hosting account (PLAN.md P1-D1, P1-D6).
#
# The agent runs it as the account's uid (never root), with a read-only root
# filesystem, all capabilities dropped and no-new-privileges. Everything the
# server writes goes to tmpfs or the account's home, and the server config
# comes from a read-only mount the agent writes (/etc/orbio/ols), as do the
# cron jobs (/etc/orbio/cron). See orbio-ols.sh for the start-up sequence.
#
# Build: make images   (CI builds it and scans it with Trivy on every push)

# ubuntu:24.04, pinned by digest (checked 2026-12-09).
FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391

# PHP versions that still receive security fixes (checked 2026-12-09 against
# php.net/supported-versions: 8.2 ends 2026-12-31, so it is not shipped).
# The agent's --php-versions flag must list the same versions.
ARG PHP_VERSIONS="83 84 85 86"
ARG OLS_VERSION="1.9.5-3+noble"

# LiteSpeed's apt signing key, committed to the repo
# (fingerprint 3E89 2522 DB44 E1B0 63D3 66C5 011A A62D EDA1 F085; `make images`
# checks it before building).
COPY litespeed-archive-keyring.gpg /usr/share/keyrings/litespeed-archive-keyring.gpg

SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
# Extensions WordPress needs or recommends. Not every extension exists for
# every PHP version yet (8.6 has no imagick or redis build), so the optional
# ones are installed where LiteSpeed publishes them.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates \
 && echo "deb [signed-by=/usr/share/keyrings/litespeed-archive-keyring.gpg] https://rpms.litespeedtech.com/debian/ noble main" \
      > /etc/apt/sources.list.d/litespeed.list \
 && apt-get update \
 && pkgs=("openlitespeed=${OLS_VERSION}") \
 && for v in ${PHP_VERSIONS}; do \
      for e in "" -common -mysql -curl -intl; do pkgs+=("lsphp${v}${e}"); done; \
      for e in -opcache -imagick -redis -apcu -igbinary; do \
        if apt-cache show "lsphp${v}${e}" >/dev/null 2>&1; then pkgs+=("lsphp${v}${e}"); fi; \
      done; \
    done \
 && apt-get install -y --no-install-recommends "${pkgs[@]}" \
 && apt-get clean \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# Strip what a customer container must not have: the WebAdmin console and its
# PHP, the example vhost, and the bundled default config. Directories that
# OpenLiteSpeed writes to are redirected into /tmp (tmpfs at run time).
# extapp-sock cannot be a symlink (OpenLiteSpeed deletes it), so the agent
# mounts a small tmpfs there.
RUN cd /usr/local/lsws \
 && rm -rf Example admin/html* admin/fcgi-bin admin/misc admin/cgid add-ons phpbuild \
 && mv conf conf.dist \
 && for d in conf logs tmp cgid cachedata admin/conf admin/logs admin/tmp; do \
      rm -rf "$d"; ln -s "/tmp/lsws/$d" "$d"; \
    done \
 && rm -rf conf.dist/httpd_config.conf* conf.dist/vhosts conf.dist/templates conf.dist/cert \
 && mkdir -p extapp-sock

# WP-CLI, pinned. The agent runs it inside the account's container as the
# account's uid (PLAN P1-D8). Checked 2026-12-09: the sha256 below is of the
# release phar, whose signature verifies against the WP-CLI release key
# 63AF 7AA1 5067 C056 16FD DD88 A3A2 E8F2 26F0 BC06.
ARG WP_CLI_VERSION="3.0.1"
ADD --checksum=sha256:9fa301a5a49818abc77f5a0c70656978487cefc53150c1abc3ac2562d733a161 \
    https://github.com/wp-cli/wp-cli/releases/download/v${WP_CLI_VERSION}/wp-cli-${WP_CLI_VERSION}.phar \
    /usr/local/lib/orbio/wp-cli.phar
RUN chmod 0644 /usr/local/lib/orbio/wp-cli.phar

# supercronic, pinned: runs the account's cron jobs inside this container
# (PLAN P1-D11). Checked 2026-12-10: the sha256 below is the digest GitHub
# publishes for the v0.2.52 release asset, and matches the download.
ARG SUPERCRONIC_VERSION="0.2.52"
ADD --checksum=sha256:e618162b8c48b42027460defcfebf68349011c99c65e263a9965623a035be48f \
    https://github.com/aptible/supercronic/releases/download/v${SUPERCRONIC_VERSION}/supercronic-linux-amd64 \
    /usr/local/bin/supercronic
RUN chmod 0755 /usr/local/bin/supercronic

COPY admin_config.conf /usr/local/lsws/conf.dist/admin_config.conf
COPY php-orbio.ini /etc/orbio/php.d/zz-orbio.ini
COPY orbio-ols.sh /usr/local/bin/orbio-ols
COPY shellrc env.sh cron-run /usr/local/lib/orbio/
RUN chmod 0755 /usr/local/bin/orbio-ols /usr/local/lib/orbio/cron-run \
 && chmod 0644 /etc/orbio/php.d/zz-orbio.ini /usr/local/lib/orbio/shellrc /usr/local/lib/orbio/env.sh

LABEL org.opencontainers.image.title="orbiopanel-ols" \
      org.opencontainers.image.description="Orbiopanel per-account OpenLiteSpeed + PHP runtime" \
      org.orbiopanel.php-versions="${PHP_VERSIONS}" \
      org.orbiopanel.wp-cli-version="${WP_CLI_VERSION}" \
      org.orbiopanel.supercronic-version="${SUPERCRONIC_VERSION}"

# Never root: the agent always sets the account's uid; this is the fallback.
USER 65534:65534
EXPOSE 8080
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/orbio-ols"]
