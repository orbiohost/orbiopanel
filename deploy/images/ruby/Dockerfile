# Orbiopanel app runtime: every supported Ruby version (PLAN.md P2-D1, P2-D2).
# One container of this image runs per Ruby app, and short-lived ones run
# its builds (P2-D3).
#
# The agent runs it as the account's uid (never root), with a read-only root
# filesystem, all capabilities dropped and no-new-privileges, like the site
# image. orbio-app selects the Ruby version (ORBIO_RUBY_VERSION), keeps the
# release's gems in the release (vendor/bundle), and runs the app's own
# command (ORBIO_CMD) with bash; nothing else is started.
#
# Build: make images   (CI builds it and scans it with Trivy on every push)

# ubuntu:24.04, pinned by digest (the same base as the other images).
FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391

SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# Build tools: git (deploys clone inside the container, never on the host),
# openssh-client (deploy keys), a compiler toolchain and the headers Ruby
# and common native gems build against: OpenSSL, libyaml (psych), zlib,
# libffi, GMP, MariaDB's client (mysql2, P2-D10), libpq (pg), libxml2 and
# libxslt. tzdata: Rails and TZInfo need the zone database.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git openssh-client \
      build-essential pkg-config libssl-dev libyaml-dev zlib1g-dev libffi-dev libgmp-dev \
      libmariadb-dev libpq-dev libxml2-dev libxslt1-dev tzdata \
 && apt-get clean \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# Ruby branches with security support, checked 2026-12-10 against
# ruby-lang.org/en/downloads/branches (3.3 security maintenance, 3.4 and 4.0
# normal maintenance; 3.2 is end of life). Compiled from the release
# tarballs; the checksums come from cache.ruby-lang.org/pub/ruby/index.txt.
# The agent's --ruby-versions flag must list the same branches.
ARG RUBY_3_3="3.3.14" RUBY_3_3_SHA="d0438ee291b0cacaf97c7a71df4c939d7f3265c8c2d1b8ffe27311f71fc680b0"
ARG RUBY_3_4="3.4.13" RUBY_3_4_SHA="d0d3bf3dd8c224a3c3b7ecd816a0f1b2cbcf4f87b5afcbdbe91d3fef177f351a"
ARG RUBY_4_0="4.0.10" RUBY_4_0_SHA="b53eef3371fa5d3e3b74340edcd015f06d5d8853968d4e539a5264fce41ed9f1"
RUN for branch in 3.3 3.4 4.0; do \
      key="${branch/./_}"; v_var="RUBY_${key}"; sum_var="RUBY_${key}_SHA"; v="${!v_var}"; sum="${!sum_var}"; \
      src="/tmp/ruby-${v}"; \
      curl -fsSL --proto '=https' -o "${src}.tar.gz" "https://cache.ruby-lang.org/pub/ruby/${branch}/ruby-${v}.tar.gz"; \
      echo "${sum}  ${src}.tar.gz" | sha256sum -c -; \
      tar -xzf "${src}.tar.gz" -C /tmp --no-same-owner; \
      (cd "${src}" && ./configure --prefix="/opt/ruby/${branch}" --disable-install-doc --enable-shared >/dev/null \
        && make -j"$(nproc)" >/dev/null && make install >/dev/null); \
      rm -rf "${src}" "${src}.tar.gz"; \
      "/opt/ruby/${branch}/bin/ruby" -e 'require "openssl"; require "psych"; require "zlib"; require "fiddle"; puts RUBY_DESCRIPTION'; \
    done

COPY orbio-app /usr/local/lib/orbio/orbio-app
RUN chmod 0755 /usr/local/lib/orbio/orbio-app

# Nothing in the image belongs to the account; the agent always sets a uid.
ENV LANG=C.UTF-8
ENTRYPOINT ["/usr/local/lib/orbio/orbio-app"]

LABEL org.opencontainers.image.title="orbiopanel-ruby" \
      org.opencontainers.image.description="Orbiopanel app runtime (Ruby)" \
      org.orbiopanel.ruby-versions="3.3 3.4 4.0"
