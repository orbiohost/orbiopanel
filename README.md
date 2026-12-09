# Orbiopanel

A secure, modern web hosting control panel: a simpler alternative to cPanel,
built first for WordPress on OpenLiteSpeed with LiteSpeed Cache.

> **Status: Phase 0 (foundation) complete, under review.** Sign-in, two-factor
> authentication, sessions, the audit log, the agent and the panel shell work end
> to end. Hosting features start in Phase 1. Sections that arrive later say so in
> the panel ("Available in Phase N") and show no fake data.

## What works now

- **Sign-in:** password, passkeys (passwordless or as a second factor), authenticator
  app (TOTP) and single-use backup codes, password reset by email.
- **Account security:** step-up re-authentication for sensitive changes, active
  sessions with revoke, sign-in history, your own activity log.
- **Protection:** rate limits and lockout with backoff, CSRF tokens, strict
  same-origin cookies, a nonce-based Content Security Policy and an append-only,
  hash-chained audit log. See [SECURITY.md](SECURITY.md).
- **Panel shell:** sidebar with all 14 sections, Ctrl+K command palette,
  notifications, light, dark and system themes, English and Hindi.
- **Dashboard:** real system information from the agent, recent activity and alerts.
- **Diagnostics (admin):** a background job that checks the database, Redis and
  agent, with its log streamed live over a WebSocket. It exercises the whole
  pipeline: API → queue → worker → agent → WebSocket.

## Roadmap

| Phase | Scope                                                                                                                                       |
| ----- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| 0     | Foundation: monorepo, auth with 2FA, design system, API and agent skeleton (**done**)                                                       |
| 1     | Core hosting: sites, domains, OpenLiteSpeed, SSL, WordPress + LiteSpeed Cache, PHP versions, databases, file manager, terminal, cron, stats |
| 2     | Apps: Node.js, Python, Django, Ruby/Rails, Git deploy, logs, rollback                                                                       |
| 3     | DNS manager, security centre, backups and restore                                                                                           |
| 4     | Email hosting                                                                                                                               |
| 5     | Users, resellers, packages, billing, white-label, multi-server                                                                              |
| 6     | Hardening, penetration-test fixes, docs, installer, update channel                                                                          |

The detailed plan, the decisions behind it and every version used are in [PLAN.md](PLAN.md).

## How it fits together

```
Browser ─▶ Caddy :443 ─┬─ panel host: /api, /ws ─▶ orbiopanel-api (Go)  ─▶ PostgreSQL 17, Redis
                       ├─ panel host: pages ────▶ orbiopanel-web (Next.js)
                       └─ site domains ─────────▶ the account's web server container
           orbiopanel-api / worker ─▶ Unix socket (gRPC) ─▶ orbiopanel-agent (root) ─▶ Caddy admin socket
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
agent uses Linux-only features (peer credentials, `openat2`).

You need:

- Go 1.27.4
- Node.js 22.12 or later (CI and production use Node 24 LTS) and pnpm 10 (`corepack enable`)
- Docker with Compose
- For code generation: sqlc 1.31.1, buf 1.76.0, protoc-gen-go 1.36.12, protoc-gen-go-grpc 1.6.2
- For the checks: golangci-lint 2.15.0, govulncheck 1.10.0, Semgrep 1.188.0, Trivy 0.77.0, Python 3

```bash
make install       # JavaScript dependencies, from the lockfile
make dev-up        # creates deploy/dev/.env and master.key with random secrets (once),
                   # then starts Postgres, Redis and Mailpit on 127.0.0.1 only
make migrate       # applies database migrations
make admin EMAIL=you@example.com NAME="Your Name"   # asks for a password
make dev           # agent, API, worker, web and dev proxy
```

Open <http://localhost:8080> and sign in. Emails (password reset) appear in Mailpit
at <http://localhost:8025>.

In development the agent runs as **your own user**, not root: Phase 0 commands only
read `/proc`. `make dev-down` stops the services and keeps their data;
`make dev-reset` deletes the data too.

`deploy/dev/.env` and `deploy/dev/master.key` hold local secrets. They are
git-ignored; never commit them.

## Checks

| Command                    | What it runs                                                                                                           |
| -------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `make lint`                | golangci-lint (with gosec), buf lint, Prettier, ESLint, TypeScript, a hidden-Unicode check and a colour-contrast check |
| `make test`                | Go unit tests (race detector) and Vitest                                                                               |
| `make fuzz`                | each Go fuzz target for 30 seconds                                                                                     |
| `make test-go-integration` | API tests against the dev Postgres and Redis (needs `make dev-up migrate`)                                             |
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
