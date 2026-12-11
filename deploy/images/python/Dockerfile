# Orbiopanel app runtime: every supported Python version (PLAN.md P2-D1, P2-D2).
# One container of this image runs per Python app, and short-lived ones run
# its builds (P2-D3).
#
# The agent runs it as the account's uid (never root), with a read-only root
# filesystem, all capabilities dropped and no-new-privileges, like the site
# image. orbio-app selects the Python version (ORBIO_PYTHON_VERSION), puts
# the release's own virtual environment (.venv) first on PATH, and runs the
# app's own command (ORBIO_CMD) with bash; nothing else is started.
#
# Build: make images   (CI builds it and scans it with Trivy on every push)

# ubuntu:24.04, pinned by digest (the same base as the site and Node.js images).
FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391

SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# Build tools: git (deploys clone inside the container, never on the host),
# openssh-client (deploy keys), a compiler toolchain and the headers that
# common packages without wheels build against: MariaDB's client for
# mysqlclient (P2-D10), libpq, libffi, libssl, libjpeg and zlib.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git openssh-client \
      build-essential pkg-config libmariadb-dev libpq-dev libffi-dev libssl-dev \
      libjpeg-dev zlib1g-dev \
 && apt-get clean \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/*

# CPython release lines with security support, checked 2026-12-10 against
# devguide.python.org/versions (3.11 until 2027-10, 3.12 until 2028-10,
# 3.13 until 2029-10, 3.14 until 2030-10, 3.15 until 2031-10; 3.10 ended
# 2026-10). Builds from astral-sh/python-build-standalone release 20261208
# (relocatable, the ones uv installs); the checksums come from that
# release's SHA256SUMS. The agent's --python-versions flag must list the
# same versions.
ARG TARGETARCH
ARG PBS="20261208"
ARG PY_3_11="3.11.18" PY_3_11_X86_64="c1f4fc504368f6dc26d486edf0a0ba49e5dbf0edaab4de11e66ff713df8c4203" PY_3_11_AARCH64="e05b8097c9b8e772bbb51b8c92bc4b6fb8a8849ec40ff9eea452eede5d017592"
ARG PY_3_12="3.12.16" PY_3_12_X86_64="540c6895268822c90e4e285ce22badfce6846c3b36cf8aef62be97cd081a6b0b" PY_3_12_AARCH64="ea457787dd6b1e2eb9eb942b7a81a61a2e55c69b61cc0e7f66a36402235ba720"
ARG PY_3_13="3.13.18" PY_3_13_X86_64="7bbc44ee15a9fc40f164506682064d1014695a9cbec99e3c1cba7ae7e37a2f4b" PY_3_13_AARCH64="a430cb35e503b93af0722a968e98e04eeb708b088de08b5c9961efe345cd7083"
ARG PY_3_14="3.14.11" PY_3_14_X86_64="93d340a59969c47302e6f8e2a4fd8014d01f83996062dc3c3881a6f57ed86d3e" PY_3_14_AARCH64="21f1164afe6e7c5908b46d4b0759bb6dc7d7bb89fb8f1e5bbcdddfd9cd3adb35"
ARG PY_3_15="3.15.3" PY_3_15_X86_64="c2c2993b2596ecab4aeee241a61d3aa52b0420782604b3dfac499c0aa8942323" PY_3_15_AARCH64="55653115ec673794ad91536ff7f2b1dbf12dc9094fb9fe980b9528b8d434a96c"
RUN case "${TARGETARCH:-amd64}" in amd64) arch=x86_64 ;; arm64) arch=aarch64 ;; *) echo "unsupported arch" >&2; exit 1 ;; esac \
 && for minor in 11 12 13 14 15; do \
      v_var="PY_3_${minor}"; sum_var="PY_3_${minor}_${arch^^}"; v="${!v_var}"; sum="${!sum_var}"; \
      f="cpython-${v}+${PBS}-${arch}-unknown-linux-gnu-install_only_stripped.tar.gz"; \
      out="/tmp/python.tar.gz"; \
      curl -fsSL --proto '=https' -o "${out}" "https://github.com/astral-sh/python-build-standalone/releases/download/${PBS}/${f/+/%2B}"; \
      echo "${sum}  ${out}" | sha256sum -c -; \
      mkdir -p "/opt/python/3.${minor}"; \
      tar -xzf "${out}" -C "/opt/python/3.${minor}" --strip-components=1 --no-same-owner; \
      rm "${out}"; \
      "/opt/python/3.${minor}/bin/python3" -c 'import ssl, sqlite3, venv'; \
    done

COPY orbio-app /usr/local/lib/orbio/orbio-app
RUN chmod 0755 /usr/local/lib/orbio/orbio-app

# Nothing in the image belongs to the account; the agent always sets a uid.
ENV LANG=C.UTF-8
ENTRYPOINT ["/usr/local/lib/orbio/orbio-app"]

LABEL org.opencontainers.image.title="orbiopanel-python" \
      org.opencontainers.image.description="Orbiopanel app runtime (Python)" \
      org.orbiopanel.python-versions="3.11 3.12 3.13 3.14 3.15"
