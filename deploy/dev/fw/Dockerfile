# Development only: a network namespace with nftables, where the agent's
# firewall is applied (--firewall container:orbiopanel-dev-fw-1) instead of
# on the machine's own tables. The same image serves as the client that
# tries to connect in the firewall tests.
FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391
RUN apt-get update \
 && apt-get install -y --no-install-recommends nftables netcat-openbsd \
 && rm -rf /var/lib/apt/lists/*
CMD ["sleep", "infinity"]
