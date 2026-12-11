# Orbiopanel

A secure, modern web hosting control panel: a simpler alternative to cPanel,
built first for WordPress on OpenLiteSpeed with LiteSpeed Cache.

> **Status: Phases 1 (core hosting), 2 (apps) and 3 (DNS, security centre,
> backups) complete; Phase 4 (email) works in development; Phase 5 (users,
> resellers, packages, billing) is under way.** Hosting accounts, sites and domains,
> automatic HTTPS, the file manager, databases, WordPress, the terminal, cron,
> usage charts and Node.js, Python and Ruby apps deployed from Git (public or
> private, by hand or on push) work end to end on a development server.
> It is not ready for production use: see the open items in
> [SECURITY.md](SECURITY.md#known-gaps-and-later-phases). Sections that arrive
> later say so in the panel ("Available in Phase N") and show no fake data.

## What works now

**Users (Phase 5, begun)**

- **Administrators, resellers and customers:** add people by email; they choose
  their own password from a link that works for 72 hours. A reseller adds and
  manages only their own customers.
- **Turn sign-in off** without touching the person's websites, reset a lost
  second factor, or delete somebody who owns no hosting accounts.
- **Packages:** disk space, sites, databases, mailboxes, apps, memory and CPU
  under one name. Give a hosting account a package, or change the package and
  all its accounts follow. The dashboard shows what is used. Disk limits are
  enforced by the kernel where the file system has user quotas (see
  `deploy/systemd/quota/orbiopanel-quota.conf`), and only measured elsewhere.
- **Resellers host on their own:** give a reseller an allowance (accounts, disk,
  sites and so on), and they make packages and hosting accounts for their
  customers within it. An account you suspend stays suspended until you resume it.

**Email (Phase 4)**

- **Mail domains, mailboxes, aliases and forwarders** on Postfix, Dovecot and
  Rspamd: mail programs read over IMAP and send over SMTP, encrypted only, each
  mailbox under its own address. Catch-all addresses, size limits with the
  space used, and switching off a mailbox's sign-in while it keeps receiving.
- **DNS help:** the MX, SPF, DKIM and DMARC records a domain needs, checked
  against the public DNS, and added for you when the zone is on this server.
- **A domain must be shown to be yours** (its MX record or a TXT record)
  before the server takes mail for it.
- **Backups include mail,** and a mailbox can be brought back from a snapshot
  into a folder of its own.
- **Webmail:** Roundcube in a locked-down container, on the mail server's own
  host name, apart from the panel.

**DNS (Phase 3)**

- **DNS hosting with PowerDNS:** add a domain as a zone and it is served by
  this server's name servers, with records for the domain and `www` already
  pointing here. Add, change and delete A, AAAA, CNAME, MX, TXT, SRV, CAA and
  NS records; each value is checked before it is published.
- **DNSSEC with one switch:** the zone is signed and the page shows the DS
  record (and the key) to give your registrar.
- **Zone import:** paste a BIND zone file, preview what it adds, removes and
  leaves out, then merge it into the zone or replace the zone's records.

**Security centre (Phase 3)**

- **Checklist, firewall and sign-in activity** for administrators: a score
  from checks that matter (two-factor sign-in for admins, the firewall, SSH root
  and password logins, waiting updates, certificates, backups); a firewall that
  keeps only the ports you choose open and blocks addresses or networks, for a
  while or for good; and recent sign-ins with the addresses that fail most, one
  click from a block.
- **CrowdSec** for administrators: the addresses it banned after attacks,
  with a warning when no bouncer enforces the bans, and one click to lift a
  ban.
- **Malware scans with ClamAV** for every user's own hosting accounts: scan
  now or let the weekly scan run, then quarantine, delete or ignore what was
  found. Quarantined files are moved into a folder no account can read.

**Backups (Phase 3)**

- **Encrypted daily backups with restic:** each hosting account gets its own
  encrypted repository holding the home folder and a dump of every database.
  Pick the time and how many daily, weekly and monthly snapshots to keep, or
  press Back up now. Browse any snapshot and restore a file, a folder or
  everything, into a new folder or in place.
- **Off-server copies:** an administrator can send every account's backups to
  S3-compatible storage (AWS S3, Backblaze B2, Wasabi, MinIO and others); they
  are encrypted before they leave the server.
- **Database restore:** load one database back from a snapshot. Its current
  contents are saved to `backups/` in the home first.
- Each snapshot also holds a list of the account's panel settings (sites,
  apps, cron jobs, DNS records), without passwords or keys.

**Apps (Phase 2)**

- **Node.js, Python and Ruby apps from Git:** add an app with a public HTTPS
  repository (or a private one over SSH, with a deploy key the panel makes), a branch, its runtime and version (Node.js 22, 24 or 26; Python
  3.11 to 3.15; Ruby 3.3, 3.4 or 4.0); presets fill in the install, build and
  start commands, for npm, pnpm, Yarn, gunicorn, uvicorn, Django, Rack and Rails
  (static files, assets and migrations included). Each app runs in its own container as the account's user,
  under the account's limits, on a port only Caddy can reach.
- **Push to deploy:** turn on the app's webhook and give its URL and secret to
  GitHub or GitLab; every signed push to the app's branch deploys that commit.
- **Deploys:** press Deploy and watch the build log live: clone, install, build,
  start, health check. The new release takes over only once it is healthy, so
  visitors never see a half-started app; a failed deploy leaves the live one
  running.
- **Releases and rollback:** the history of every deploy with its commit; roll
  back to an earlier release in seconds without rebuilding. The live release and
  the newest four are kept on disk.
- **Environment variables:** stored encrypted, never shown again after saving;
  saving restarts the app with them.
- **Domains, logs and usage:** domains with automatic HTTPS, the app's live
  output (stdout and stderr) in the browser, and charts of its CPU, memory,
  network, requests and bandwidth.

**Hosting (Phase 1)**

- **Hosting accounts:** the admin creates them and assigns them to a user. Each
  account is a Linux user with its own home and its own web server container
  (OpenLiteSpeed with PHP 8.3, 8.4, 8.5 and 8.6), with CPU, memory and process
  limits, on its own Docker network.
- **Sites and domains:** add a site with its domains (`www.` included), choose
  the PHP version and document root, redirect aliases to the primary domain, and
  see whether each domain's DNS points at this server.
- **HTTPS:** Caddy in front of every site gets and renews certificates
  automatically (Let's Encrypt, ZeroSSL as fallback) once DNS is right, or serves
  a certificate you upload. Expiry warnings arrive as notifications.
- **File manager:** browse, upload (resumable, large files), download, edit with
  a code editor, zip and unzip, permissions, a trash, all as the account's user
  and never outside its home.
- **Databases:** MariaDB databases and users with per-database privileges,
  password resets, export and import (`.sql`, `.sql.gz`).
- **WordPress:** a one-step installer with LiteSpeed Cache, then updates of core,
  plugins and themes, an integrity check and cache controls.
- **Terminal:** a shell in the browser, inside the account's container, as the
  account's user, with `php` and `wp` ready.
- **Cron:** scheduled jobs with presets, a preview of the next runs, run history
  with output, and a notice when a job fails.
- **Usage:** charts of the server's and each account's CPU, memory, network and
  disk, and each site's requests and bandwidth (1 hour to 30 days), with a
  warning at 90% of an account's disk limit.

**Foundation (Phase 0)**

- **Sign-in:** password, passkeys (passwordless or as a second factor), authenticator
  app (TOTP) and single-use backup codes, password reset by email.
- **Account security:** step-up re-authentication for sensitive changes, active
  sessions with revoke, sign-in history, your own activity log.
- **Protection:** rate limits and lockout with backoff, CSRF tokens, strict
  same-origin cookies, a nonce-based Content Security Policy and an append-only,
  hash-chained audit log. See [SECURITY.md](SECURITY.md).
- **Panel shell:** sidebar with all 14 sections, Ctrl+K command palette,
  notifications, light, dark and system themes, English and Hindi.
- **Diagnostics (admin):** a background job that checks the database, Redis and
  agent, with its log streamed live over a WebSocket.

## Roadmap

| Phase | Scope                                                                                                                                                  |
| ----- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| 0     | Foundation: monorepo, auth with 2FA, design system, API and agent skeleton (**done**)                                                                  |
| 1     | Core hosting: sites, domains, OpenLiteSpeed, SSL, WordPress + LiteSpeed Cache, PHP versions, databases, file manager, terminal, cron, stats (**done**) |
| 2     | Apps: Node.js, Python, Django, Ruby/Rails, Git deploy with deploy keys and webhooks, logs, rollback (**done**)                                         |
| 3     | DNS manager, security centre, backups and restore (**done**)                                                                                           |
| 4     | Email hosting (**done in development**, untried on a real server)                                                                                      |
| 5     | Users, resellers, packages, billing, white-label, multi-server (**users, packages and resellers done**)                                                |
| 6     | Hardening, penetration-test fixes, docs, installer, update channel                                                                                     |

The detailed plan, the decisions behind it, what changed while building it and
every version used are in [PLAN.md](PLAN.md).

## How it fits together

```
Browser ─▶ Caddy :443 ─┬─ panel host: /api, /ws ─▶ orbiopanel-api (Go)  ─▶ PostgreSQL 17, Redis
                       ├─ panel host: pages ────▶ orbiopanel-web (Next.js)
                       └─ site domains ─────────▶ the account's container (OpenLiteSpeed + PHP, cron)
           orbiopanel-api / worker ─▶ Unix socket (gRPC) ─▶ orbiopanel-agent (root) ─┬─▶ Caddy admin socket
                                                                                       ├─▶ Docker Engine (account containers)
                                                                                       ├─▶ MariaDB (socket)
                                                                                       └─▶ account users and homes
```

The agent writes Caddy's whole configuration (panel route, every site domain,
redirects, uploaded certificates) and loads it through Caddy's admin socket;
Caddy gets and renews the automatic HTTPS certificates itself.

- **apps/web**: Next.js 16 (React 19, Tailwind 4, shadcn/ui). Holds no secrets; every decision is made by the API.
- **apps/api**: Go. HTTP API (chi + Huma, OpenAPI 3.1 generated from code), background worker (Asynq), migrations (goose), queries (sqlc).
- **apps/agent**: Go. The only process with root. It accepts typed, allow-listed gRPC commands from the API's Unix user only.
- **packages/ui**: design tokens and components. **packages/types**: TypeScript types generated from the API's OpenAPI document. **packages/proto**: the agent contract. **packages/config**: shared TypeScript, ESLint and Prettier settings.
- **deploy/**: development services (Docker Compose), hardened systemd units (with a drop-in that points Caddy at the agent's config), the Docker address-pool setting every server needs ([deploy/docker](deploy/docker/README.md)) and helper scripts.

## Development setup

Development happens on **Linux** (Ubuntu 24.04, or WSL2 on Windows), because the
agent uses Linux-only features (peer credentials, `openat2`, user and file
ownership).

You need:

- Go 1.27.4
- Node.js 22.12 or later (CI and production use Node 24 LTS) and pnpm 10 (`corepack enable`)
- Docker Engine with Compose (account containers need Docker Engine; see
  [deploy/docker](deploy/docker/README.md) for the address-pool setting)
- `sudo` rights: the agent runs as root in development too (below)
- For code generation: sqlc 1.31.1, buf 1.76.0, protoc-gen-go 1.36.12, protoc-gen-go-grpc 1.6.2
- For the checks: golangci-lint 2.15.0, govulncheck 1.10.0, Semgrep 1.188.0, Trivy 0.77.0, Python 3

```bash
make install       # JavaScript dependencies, from the lockfile
make dev-up        # creates deploy/dev/.env and master.key with random secrets (once),
                   # then starts Postgres, Redis, Mailpit, MariaDB and the Pebble test CA
                   # (TCP ports on 127.0.0.1 only; MariaDB on a socket)
make migrate       # applies database migrations
make images        # builds the site image (OpenLiteSpeed + PHP, about 160 MB)
make caddy         # downloads the pinned Caddy binary (checksum verified)
make admin EMAIL=you@example.com NAME="Your Name"   # asks for a password
make dev           # agent (as root, via sudo), API, worker, web, Caddy and the dev proxy
```

Open <http://localhost:8080> and sign in. Emails (password reset) appear in Mailpit
at <http://localhost:8025>. Sites are served by Caddy on `127.0.0.1:8480` (HTTP)
and `127.0.0.1:8443` (HTTPS, certificates from the Pebble test CA). Webmail for
the dev mailboxes is at <http://localhost:8083>.

In development the agent runs as **root** (it creates Linux users and
containers), but it is confined to `/srv/orbiopanel-dev`: account homes, server
config and Caddy's config all live there. `make dev-down` stops the services and
keeps their data; `make dev-reset` deletes the data too. Hosting accounts made in
development remain as `h_*` Linux users until you delete them in the panel.

`deploy/dev/.env` and `deploy/dev/master.key` hold local secrets. They are
git-ignored; never commit them.

## Checks

| Command                    | What it runs                                                                                                           |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `make lint`                | golangci-lint (with gosec), buf lint, Prettier, ESLint, TypeScript, a hidden-Unicode check and a colour-contrast check |
| `make test`                | Go unit tests (race detector) and Vitest                                                                               |
| `make fuzz`                | each Go fuzz target for 30 seconds                                                                                     |
| `make test-go-integration` | API tests against the dev Postgres and Redis (needs `make dev-up migrate`)                                             |
| `make test-agent-root`     | agent tests that need root: real users, file ownership, symlink checks, containers and databases (uses `sudo`)         |
| `make test-agent-quota`    | disk limits on a temporary ext4 image with user quotas (uses `sudo`)                                                   |
| `make e2e`                 | Playwright end to end, including axe accessibility scans in both themes (needs `make dev` running)                     |
| `make security`            | govulncheck, pnpm audit, Semgrep and its self-test, Trivy                                                              |
| `make gen-check`           | fails if generated code (sqlc, protobuf, OpenAPI, TypeScript types) is stale                                           |
| `make check`               | lint, test, security and gen-check together                                                                            |

CI (`.github/workflows/ci.yml`) runs all of these, including the integration and
end-to-end tests against a production build of the web app.

## Contributing

- Small commits with clear messages (`feat(api): …`, `fix(web): …`).
- Read the [rules for contributors](SECURITY.md#rules-for-contributors) first, in particular: no shell commands, SQL only through sqlc, every request authorised on the server.
- Every user-facing string goes through next-intl, in both `apps/web/messages/en.json` and `hi.json` (a test checks they match). The Hindi text needs review by a native speaker.
- After changing the API, run `make gen` and commit the regenerated files.

## Licence

To be decided before the first public release. Third-party components are listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
