# Orbiopanel app runtime: every supported Node.js version (PLAN.md P2-D1, P2-D2).
# One container of this image runs per app, and short-lived ones run its
# builds (P2-D3).
#
# The agent runs it as the account's uid (never root), with a read-only root
# filesystem, all capabilities dropped and no-new-privileges, like the site
# image. orbio-app selects the Node.js version (ORBIO_NODE_VERSION) and runs
# the app's own command (ORBIO_CMD) with bash; nothing else is started.
#
# Build: make images   (CI builds it and scans it with Trivy on every push)

# ubuntu:24.04, pinned by digest (the same base as the site image).
FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391

SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# Build tools: git (deploys clone inside the container, never on the host),
# openssh-client (deploy keys, Phase 2b), and a compiler toolchain plus
# python3 for native npm modules (node-gyp).
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git openssh-client \
      build-essential python3 xz-utils \
 && apt-get clean \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# Node.js release lines with security support, checked 2026-12-10 against
# github.com/nodejs/Release (22 until 2027-04-30, 24 until 2028-04-30,
# 26 until 2029-04-30). The checksums come from each release's
# SHASUMS256.txt, whose signature verified against nodejs/release-keys.
# The agent's --node-versions flag must list the same majors.
ARG TARGETARCH
ARG NODE_22="22.24.0" NODE_22_X64="d97f6cf3dcda8aac8401ffc168b0e6b6debb387a10816752e40e4bc88de33fa2" NODE_22_ARM64="2c80687029b236cb3db838be270e061391b6cee0bf32ac9aa303a3f15c405152"
ARG NODE_24="24.24.0" NODE_24_X64="e18f625c59096773a08eabc889e41a9b44a265478ca3ad36441b66f8216dde17" NODE_24_ARM64="1d72b6c0f94bed300f455af7a57c373b1b899cf6768c51176b336a200db5de31"
ARG NODE_26="26.15.0" NODE_26_X64="8cca2e7a67e8e7d21ba7929638b18c5ad1c77a3229c1105b687dd1522b7c3fc6" NODE_26_ARM64="9e5b85bcf94d014fa1790a3215f9d72974ad5832fa9f9b9459fa01d415fd30af"
RUN case "${TARGETARCH:-amd64}" in amd64) arch=x64 ;; arm64) arch=arm64 ;; *) echo "unsupported arch" >&2; exit 1 ;; esac \
 && for major in 22 24 26; do \
      v_var="NODE_${major}"; sum_var="NODE_${major}_${arch^^}"; v="${!v_var}"; sum="${!sum_var}"; \
      f="node-v${v}-linux-${arch}.tar.xz"; \
      curl_out="/tmp/${f}"; \
      curl -fsSL --proto '=https' -o "${curl_out}" "https://nodejs.org/dist/v${v}/${f}"; \
      echo "${sum}  ${curl_out}" | sha256sum -c -; \
      mkdir -p "/opt/node/${major}"; \
      tar -xJf "${curl_out}" -C "/opt/node/${major}" --strip-components=1 --no-same-owner; \
      rm "${curl_out}"; \
    done

# Corepack 0.37.0 for pnpm and yarn (Node.js 25 and later no longer bundle
# it). The sha256 is of the npm tarball, whose sha512 integrity matched the
# registry's on 2026-12-10.
ADD --checksum=sha256:6d6d915f2ff791d251248003ba839842735be525adec278f7058755c51f5ef60 \
    https://registry.npmjs.org/corepack/-/corepack-0.37.0.tgz /tmp/corepack.tgz
RUN mkdir -p /opt/corepack/lib /opt/corepack/bin \
 && tar -xzf /tmp/corepack.tgz -C /opt/corepack/lib --strip-components=1 --no-same-owner \
 && rm /tmp/corepack.tgz \
 && PATH="/opt/node/24/bin:${PATH}" node /opt/corepack/lib/dist/corepack.js enable --install-directory /opt/corepack/bin \
 && ln -s ../lib/dist/corepack.js /opt/corepack/bin/corepack

COPY orbio-app /usr/local/lib/orbio/orbio-app
RUN chmod 0755 /usr/local/lib/orbio/orbio-app

# Nothing in the image belongs to the account; the agent always sets a uid.
ENV LANG=C.UTF-8
ENTRYPOINT ["/usr/local/lib/orbio/orbio-app"]

LABEL org.opencontainers.image.title="orbiopanel-node" \
      org.opencontainers.image.description="Orbiopanel app runtime (Node.js)" \
      org.orbiopanel.node-versions="22 24 26"
