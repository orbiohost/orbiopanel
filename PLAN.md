# Orbiopanel — PLAN.md (Phase 0: Foundation)

Status: **Phase 0 built; awaiting your review.** What changed from this plan while building it is in §13.

This plan covers Phase 0 in detail and sketches later phases only where Phase 0 decisions affect them (tenancy, agent protocol, deployment). Each later phase gets its own plan section before work starts.

---

## 1. Decisions I need from you

You asked me to check with you before choosing anything the brief doesn't list. These are those choices. Each has my recommendation; reply "approve all" or change any by number.

| #   | Decision                                                         | Recommendation                                                                                                                                                                                                     | Alternatives                    | Why                                                                                                                                                             |
| --- | ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| D1  | **Dev environment** (this PC is Windows 11; Go is not installed) | **WSL2 Ubuntu 24.04** with Docker; repo stays on `E:` or moves into the WSL filesystem for speed                                                                                                                   | Native Windows + Docker Desktop | The agent needs Linux (`SO_PEERCRED`, nftables, Linux users). Developing on the target OS means tests match production.                                         |
| D2  | API ↔ agent transport                                            | **gRPC over a Unix socket** with a peer-credential check now; **the same gRPC service over mTLS with pinned certs** in Phase 5 (multi-server)                                                                      | Plain JSON over a Unix socket   | One protobuf contract gives typed commands (the allow-list _is_ the `.proto`), streaming for long jobs, and works locally and remotely.                         |
| D3  | OpenAPI approach                                                 | **Code-first with Huma v2 on chi** (`humachi`): Go request/response structs become the OpenAPI 3.1 spec, and Huma validates every request against it                                                               | Spec-first with oapi-codegen    | "OpenAPI generated" with no drift between code and spec; validation comes free. WebSocket routes sit beside it on plain chi.                                    |
| D4  | Frontend API client                                              | **openapi-typescript** (types) + **openapi-fetch** (typed client), generated into `packages/types`                                                                                                                 | orval, hey-api                  | Small, no runtime magic, works in Server Components.                                                                                                            |
| D5  | DB migrations                                                    | **goose** (plain SQL files, embedded in the binary); sqlc reads the same files                                                                                                                                     | golang-migrate, Atlas           | Simple; can run at API start-up or via `orbiopanel-api migrate`.                                                                                                |
| D6  | Protobuf tooling                                                 | **buf** (lint + breaking-change check + codegen)                                                                                                                                                                   | protoc directly                 | Catches breaking agent-contract changes in CI.                                                                                                                  |
| D7  | Go libraries for auth                                            | `golang.org/x/crypto/argon2` (Argon2id), `pquerna/otp` (TOTP), `go-webauthn/webauthn` (passkeys)                                                                                                                   | —                               | Standard, maintained, no custom crypto.                                                                                                                         |
| D8  | Front-end passkey helper                                         | `@simplewebauthn/browser`                                                                                                                                                                                          | Raw WebAuthn API                | Handles base64url and browser quirks.                                                                                                                           |
| D9  | Front-end unit tests                                             | **Vitest** + Testing Library; Playwright for end-to-end                                                                                                                                                            | Jest                            | Fast, ESM-native.                                                                                                                                               |
| D10 | Lint/format                                                      | **ESLint (flat config) + Prettier** for TS; **golangci-lint** (includes gosec) for Go                                                                                                                              | Biome                           | ESLint has the Next.js and a11y plugins we need.                                                                                                                |
| D11 | Dev mail catcher (password reset, alerts)                        | **Mailpit** in Docker Compose, dev only                                                                                                                                                                            | MailHog (unmaintained)          | Lets us test reset emails without real SMTP.                                                                                                                    |
| D12 | Edge proxy (affects Phase 0 deploy layout)                       | **Caddy**                                                                                                                                                                                                          | Traefik                         | On-demand TLS, admin API we can drive from the agent, DNS-challenge plugins for both Cloudflare and PowerDNS.                                                   |
| D13 | How the panel itself runs in production                          | **Native systemd services** (web, api, worker as separate unprivileged users; agent as root) with systemd sandboxing. **PostgreSQL 17 and Redis from official apt repos.** Docker is used only for customer sites. | Panel in Docker Compose         | Peer-credential checks and systemd hardening are simpler and stronger without container user-namespace mapping. Customer workloads stay isolated in containers. |
| D14 | Node.js version                                                  | **Node 24 LTS** in production and CI (you have Node 22 locally; I'll ask before upgrading it)                                                                                                                      | Node 22                         | Next 16 supports both; 24 has the longer support window.                                                                                                        |
| D15 | Locale routing                                                   | **Cookie/profile-based locale, no `/en` or `/hi` URL prefix**                                                                                                                                                      | Prefixed routes                 | A logged-in control panel doesn't need SEO URLs.                                                                                                                |
| D16 | Brand accent colour                                              | **Indigo-violet** (`oklch(0.55 0.2 275)` light / `oklch(0.68 0.17 275)` dark), checked for WCAG AA                                                                                                                 | Teal, blue, your brand colour   | Tell me if you have a logo or brand colour.                                                                                                                     |
| D17 | First admin account                                              | **CLI:** `orbiopanel-api admin create --email …` (run by the installer, prompts for password)                                                                                                                      | First-run web setup page        | No unauthenticated setup page exposed on the internet.                                                                                                          |
| D18 | Passkeys                                                         | **Both** passwordless login **and** use as a second factor                                                                                                                                                         | Second factor only              | Best UX; same credential store.                                                                                                                                 |
| D19 | Git                                                              | `git init` with a `main` branch, conventional-commit messages (`feat(api): …`). Please confirm the commit author name and email to use.                                                                            | —                               | You asked for small reviewable commits.                                                                                                                         |
| D20 | License                                                          | Ask later (before first public release)                                                                                                                                                                            | —                               | Not needed for Phase 0.                                                                                                                                         |

---

## 2. Versions (checked 2026-12-08; re-checked at install time and pinned by lockfiles)

| Area  | Package                                                                | Version                                        |
| ----- | ---------------------------------------------------------------------- | ---------------------------------------------- |
| Go    | toolchain                                                              | 1.27.4                                         |
| Go    | chi / pgx / go-redis / asynq                                           | v5.5.0 / v5.13.0 / v9.24.1 / v0.26.0           |
| Go    | huma / goose / sqlc                                                    | v2.41.0 / v3.30.2 / v1.31.1                    |
| Go    | grpc / go-webauthn / pquerna-otp                                       | v1.85.0 / v0.18.2 / v1.5.0                     |
| JS    | next / react / typescript                                              | 16.5.1 / 19.3.1 / **6.0.3** (see §13)          |
| JS    | tailwindcss / shadcn CLI / turbo                                       | 4.3.5 / 4.24.1 / 2.11.14                       |
| JS    | next-intl / next-themes / lucide-react                                 | 4.16.4 / 0.4.6 / 1.89.0                        |
| JS    | TanStack Query / Table                                                 | 5.108.7 / 9.3.1                                |
| JS    | react-hook-form / zod / sonner / recharts                              | 7.93.0 / 4.6.7 / 2.0.8 / 3.11.3                |
| JS    | @xterm/xterm / @monaco-editor/react                                    | 6.0.0 / 4.7.0 (Phase 1)                        |
| JS    | vitest / @playwright/test                                              | 5.1.2 / 1.65.2                                 |
| JS    | openapi-typescript / openapi-fetch                                     | 7.13.0 / 0.17.0                                |
| Infra | PostgreSQL / Redis / Mailpit (dev)                                     | 17.12 / 8.12.1 / 1.34.1                        |
| Tools | golangci-lint / govulncheck / buf / protoc-gen-go / protoc-gen-go-grpc | 2.15.0 / 1.10.0 / 1.76.0 / 1.36.12 / 1.6.2     |
| Tools | Semgrep / Trivy / Caddy (config validated with)                        | 1.188.0 / 0.77.0 / 2.11.9                      |
| CI    | Node.js / GitHub Actions                                               | 24.23.0 / all pinned by commit SHA in `ci.yml` |

TypeScript 7 is new (the native compiler). If any tool in the chain (Next, ESLint plugins) doesn't support it yet, I'll pin 6.x and tell you rather than work around it quietly.

On "Luma-style" shadcn surfaces: at install time I'll check whether shadcn CLI v4 ships a style preset by that name. If it does, I'll use it. If not, I'll build the same soft-surface look from our own design tokens and tell you.

---

## 3. Architecture (Phase 0 slice)

```
Browser ──HTTPS──► Caddy (edge, :443)
                     ├─ /api/*, /ws/*  ──► orbiopanel-api   (Go, user: orbio-api, 127.0.0.1:8080)
                     └─ everything else ─► orbiopanel-web   (Next.js, user: orbio-web, 127.0.0.1:3000)
                                              └─ Server Components call the API on 127.0.0.1:8080,
                                                 forwarding the session cookie

orbiopanel-api ──► PostgreSQL 17 (role: orbio_app; audit table INSERT/SELECT only)
               ──► Redis (sessions cache, rate limits, Asynq queue, pub/sub for job logs)
orbiopanel-worker (same Go binary, `worker` subcommand, user: orbio-api) ──► Asynq jobs
api + worker ──gRPC over /run/orbiopanel/agent.sock──► orbiopanel-agent (root)
                                                        checks SO_PEERCRED uid == orbio-api
```

- **One origin** for web and API, so cookies are `SameSite=Strict` and CORS can be "deny all cross-origin".
- **The web app holds no secrets and makes no decisions.** Every check happens in the API.
- **Long tasks:** the API enqueues an Asynq job and returns `202 {job_id}`. The worker runs it, writes progress to `jobs`/`job_logs` and publishes to Redis. The browser follows it over `/ws/v1/jobs/{id}`.

---

## 4. Folder structure

```
orbiopanel/
├─ PLAN.md  README.md  SECURITY.md  LICENSE (later)
├─ package.json  pnpm-workspace.yaml  pnpm-lock.yaml  turbo.json  .npmrc
├─ go.work                         # ties apps/api + apps/agent + packages/proto
├─ .github/workflows/ci.yml        # lint, test, govulncheck, pnpm audit, gosec, semgrep, trivy, build
├─ .semgrep.yml  .golangci.yml  buf.yaml  buf.gen.yaml
│
├─ apps/
│  ├─ web/                         # Next.js 16
│  │  ├─ src/app/
│  │  │  ├─ (auth)/login, login/2fa, forgot-password, reset-password
│  │  │  ├─ (panel)/layout.tsx     # sidebar + top bar shell
│  │  │  ├─ (panel)/dashboard, sites, wordpress, apps, email, dns, databases,
│  │  │  │          files, terminal, cron, backups, security, users, settings
│  │  │  │          (Phase 0: dashboard + settings/account|security|sessions work;
│  │  │  │           the rest are reachable routes showing an empty state that
│  │  │  │           says "Available in Phase N" — no fake data)
│  │  │  └─ layout.tsx  globals.css
│  │  ├─ src/proxy.ts              # Next 16 proxy (formerly middleware): CSP nonce, auth redirect
│  │  ├─ src/components/           # app-specific: sidebar, topbar, command-palette, theme-toggle…
│  │  ├─ src/lib/api/              # openapi-fetch client (server + browser variants)
│  │  ├─ src/i18n/  messages/en.json  messages/hi.json
│  │  └─ e2e/                      # Playwright tests
│  ├─ api/                         # Go module: github.com/orbiopanel/orbiopanel/apps/api
│  │  ├─ cmd/orbiopanel-api/main.go    # subcommands: serve | worker | migrate | admin create | openapi
│  │  ├─ internal/
│  │  │  ├─ config/        # env + file config, master-key loading
│  │  │  ├─ http/          # chi router, Huma registration, middleware (requestid, auth, csrf,
│  │  │  │                 #   ratelimit, secure headers, audit, recover, body limits)
│  │  │  ├─ auth/          # passwords, sessions, totp, webauthn, backup codes, lockout
│  │  │  ├─ authz/         # role + ownership policy (one place, unit tested)
│  │  │  ├─ users/  notifications/  audit/  jobs/  system/
│  │  │  ├─ ws/            # WebSocket hub (job log streaming)
│  │  │  ├─ crypto/        # AES-256-GCM envelope encryption for secrets at rest
│  │  │  ├─ mail/          # SMTP sender (Mailpit in dev)
│  │  │  ├─ agentclient/   # gRPC client to the agent
│  │  │  ├─ validate/      # shared validators: email, domain, username, path (fuzz-tested)
│  │  │  └─ db/
│  │  │     ├─ migrations/ # goose SQL
│  │  │     ├─ queries/    # sqlc .sql
│  │  │     └─ sqlc/       # generated code (committed)
│  │  ├─ sqlc.yaml
│  │  └─ openapi.json      # generated, committed, CI fails if stale
│  └─ agent/                       # Go module, root daemon
│     ├─ cmd/orbiopanel-agent/main.go
│     └─ internal/
│        ├─ server/        # gRPC server on Unix socket, peer-cred interceptor, audit interceptor
│        ├─ commands/      # one file per allow-listed command (Phase 0: system_info.go)
│        ├─ execsafe/      # the ONLY place that runs processes: exec.Command with arg arrays,
│        │                 #   fixed binary paths, env scrubbing, timeouts, output caps
│        └─ pathsafe/      # resolve + confine paths, reject symlink escapes (openat2 RESOLVE_BENEATH)
├─ packages/
│  ├─ ui/                          # shadcn/ui components + design tokens (CSS variables), shared
│  ├─ types/                       # generated TS from apps/api/openapi.json
│  ├─ proto/                       # agent.proto + generated Go (buf)
│  └─ config/                      # shared tsconfig, eslint, prettier
└─ deploy/
   ├─ compose.dev.yaml             # postgres:17, redis, mailpit (dev only)
   ├─ systemd/                     # orbiopanel-{web,api,worker,agent}.service with hardening
   ├─ caddy/Caddyfile
   └─ install.sh                   # Phase 6 (stub NOT created in Phase 0)
```

---

## 5. Data model (Phase 0)

PostgreSQL 17. All IDs are UUIDv7 (time-ordered; Postgres 17 needs a small SQL function for this; PG 18 has it built in). All timestamps are `timestamptz`. Secrets are encrypted with AES-256-GCM using a master key in `/etc/orbiopanel/master.key` (mode 0400, owner `orbio-api`), never in the DB. Each ciphertext stores a `key_version` so keys can be rotated.

Tenant scoping, used from Phase 1 on: every customer resource has `owner_id → users.id`. A reseller manages users where `users.parent_id = reseller.id`. All checks go through `internal/authz`.

```sql
users
  id uuid pk, email citext unique not null, name text not null,
  role text not null check (role in ('admin','reseller','user')),
  parent_id uuid null → users(id)        -- reseller that owns this user
  password_hash text null                -- Argon2id PHC string; null = passkey-only
  status text not null default 'active'  -- active | disabled
  locale text not null default 'en'  theme text not null default 'system'
  failed_logins int not null default 0, locked_until timestamptz null,
  password_changed_at, created_at, updated_at

user_totp
  user_id uuid pk → users, secret_enc bytea, key_version int,
  confirmed_at timestamptz null, last_used_step bigint   -- blocks reuse of the same code

webauthn_credentials
  id uuid pk, user_id → users, credential_id bytea unique, public_key bytea,
  sign_count bigint, transports text[], aaguid uuid, name text,
  backup_eligible bool, backup_state bool, created_at, last_used_at

backup_codes
  id uuid pk, user_id → users, code_hash text,   -- Argon2id; 10 codes, single use
  used_at timestamptz null, created_at

sessions
  id uuid pk, user_id → users,
  token_hash bytea unique                  -- SHA-256 of the 256-bit cookie token; raw token never stored
  state text not null                      -- 'mfa_pending' | 'active'
  created_at, last_seen_at, expires_at,    -- idle 30 min, absolute 12 h (configurable)
  reauth_at timestamptz null,              -- step-up for sensitive actions (5 min window)
  ip inet, user_agent text, revoked_at timestamptz null

login_events
  id uuid pk, user_id null → users, email_attempted citext,
  ip inet, user_agent text,
  method text   -- password | passkey | totp | backup_code
  result text   -- success | bad_password | bad_mfa | locked | disabled | rate_limited
  created_at

password_reset_tokens
  id uuid pk, user_id → users, token_hash bytea unique, expires_at (30 min), used_at null

audit_log                                  -- append-only
  id bigint generated always as identity pk,
  at timestamptz, actor_user_id uuid null, actor_ip inet, request_id text,
  action text      -- e.g. 'auth.login', 'user.totp.enable', 'agent.system_info'
  target_type text, target_id text, result text, -- success | denied | error
  metadata jsonb   -- never secrets; passed through a redactor
  prev_hash bytea, hash bytea              -- SHA-256 chain, so tampering is detectable
  -- app role has INSERT + SELECT only; a trigger rejects UPDATE/DELETE/TRUNCATE

jobs
  id uuid pk, owner_id → users, kind text, status text (queued|running|succeeded|failed|cancelled),
  progress int, error text null, created_at, started_at, finished_at

job_logs
  id bigint pk, job_id → jobs, at timestamptz, stream text (info|warn|error), line text

notifications
  id uuid pk, user_id → users, kind text, title text, body text,
  link text null, read_at null, created_at

settings                                   -- panel-wide key/value, admin only
  key text pk, value jsonb, updated_at, updated_by
```

Two DB roles: `orbio_migrate` (owns the schema, used only by `migrate`) and `orbio_app` (DML only, no DDL, no UPDATE/DELETE on `audit_log`).

**Redis keys:** `sess:{token_hash}` (session cache, 30-min TTL, Postgres is the source of truth), `rl:{scope}:{key}` (rate-limit buckets), `asynq:*`, and the pub/sub channel `job:{id}`.

---

## 6. API list (Phase 0)

Base `/api/v1`. JSON. Errors use RFC 9457 `application/problem+json`. All endpoints need an active session unless marked 🔓. Any endpoint that changes state needs the `X-CSRF-Token` header (see §7).

**Health**

| Method | Path          | Notes                                         |
| ------ | ------------- | --------------------------------------------- |
| GET    | `/healthz` 🔓 | liveness                                      |
| GET    | `/readyz` 🔓  | DB + Redis + agent reachable (localhost only) |

**Auth**

| Method | Path                             | Notes                                                                                                               |
| ------ | -------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| GET    | `/auth/csrf` 🔓                  | issues the CSRF token                                                                                               |
| POST   | `/auth/login` 🔓                 | email + password → `active` session, or `mfa_pending` session + allowed methods. Rate-limited, lockout with backoff |
| POST   | `/auth/login/totp`               | for an `mfa_pending` session → rotates to `active`                                                                  |
| POST   | `/auth/login/backup-code`        | same flow, uses up one code                                                                                         |
| POST   | `/auth/passkey/login/options` 🔓 | WebAuthn assertion challenge (passwordless or 2FA)                                                                  |
| POST   | `/auth/passkey/login/verify` 🔓  | verifies, rotates session                                                                                           |
| POST   | `/auth/reauth`                   | password, TOTP or passkey → sets `reauth_at` (step-up)                                                              |
| POST   | `/auth/logout`                   | revokes the current session                                                                                         |
| POST   | `/auth/password/forgot` 🔓       | always 202 (no account enumeration); emails a link                                                                  |
| POST   | `/auth/password/reset` 🔓        | token + new password; revokes all sessions                                                                          |

**Me (account & security)**

| Method         | Path                            | Notes                                                                |
| -------------- | ------------------------------- | -------------------------------------------------------------------- |
| GET / PATCH    | `/me`                           | profile, locale, theme                                               |
| POST           | `/me/password`                  | step-up required; revokes other sessions                             |
| POST           | `/me/totp/setup`                | step-up; returns secret + `otpauth://` URI (QR drawn in the browser) |
| POST           | `/me/totp/confirm`              | verifies the first code, enables TOTP, returns 10 backup codes once  |
| DELETE         | `/me/totp`                      | step-up                                                              |
| POST           | `/me/backup-codes`              | step-up; regenerates the codes, shown once                           |
| GET            | `/me/passkeys`                  | list                                                                 |
| POST           | `/me/passkeys/register/options` | step-up                                                              |
| POST           | `/me/passkeys/register/verify`  |                                                                      |
| PATCH / DELETE | `/me/passkeys/{id}`             | rename / remove (step-up)                                            |
| GET            | `/me/sessions`                  | device, IP, last seen, current flag                                  |
| DELETE         | `/me/sessions/{id}`             | revoke one                                                           |
| DELETE         | `/me/sessions`                  | revoke all except the current one                                    |
| GET            | `/me/login-history`             | paginated `login_events`                                             |
| GET            | `/me/activity`                  | own audit entries (dashboard "Recent activity")                      |
| GET            | `/me/notifications`             | top-bar list                                                         |
| POST           | `/me/notifications/read`        | mark ids, or all, as read                                            |

**System (admin)**

| Method | Path                  | Notes                                                                             |
| ------ | --------------------- | --------------------------------------------------------------------------------- |
| GET    | `/system/info`        | calls the agent `SystemInfo` command directly (fast)                              |
| POST   | `/system/diagnostics` | enqueues a job: DB, Redis and agent checks, with logged progress → `202 {job_id}` |
| GET    | `/jobs/{id}`          | owner or admin                                                                    |
| GET    | `/jobs/{id}/logs`     | paginated history                                                                 |

**WebSocket**

| Path               | Notes                                                                                       |
| ------------------ | ------------------------------------------------------------------------------------------- |
| `/ws/v1/jobs/{id}` | session cookie + strict `Origin` check + ownership; replays history then streams live lines |

**Dashboard metrics:** CPU, RAM, disk and bandwidth charts need node-exporter, which is a host install, so the real charts land in Phase 1 with "stats". In Phase 0 the dashboard shows real data only: system info from the agent, recent activity and alerts (notifications). Chart areas show an empty state saying metrics arrive in Phase 1. No mock numbers.

**Agent gRPC contract (Phase 0)**

```proto
service Agent {
  rpc SystemInfo(SystemInfoRequest) returns (SystemInfoResponse);
  // hostname, OS/kernel, uptime, CPU count, memory total, agent version, time
}
message RequestMeta { string request_id = 1; string actor_user_id = 2; }  // in every request; agent logs it
```

- Socket `/run/orbiopanel/agent.sock`, directory 0750 `root:orbio-agent`, socket 0660. Only `orbio-api` is in group `orbio-agent`.
- An interceptor reads `SO_PEERCRED` and rejects any uid other than `orbio-api`'s uid.
- Unknown methods are rejected by gRPC itself. Every call is logged by the agent with its `RequestMeta`.
- `SystemInfo` reads `/proc` and `uname` syscalls directly. It starts no processes.

---

## 7. Security design for Phase 0

| Risk                      | Control                                                                                                                                                                                                                                                                                                                                                 |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Password theft / cracking | Argon2id (m=64 MiB, t=3, p=2, tuned to about 250 ms on the target), 16-byte salt, PHC format. Minimum length 12, checked against a bundled list of the top 100k breached passwords (offline, no external call).                                                                                                                                         |
| Brute force               | Redis rate limits: login 5/min per IP+email and 20/min per IP; 2FA 5 per session then the session is killed; reset 3/hour per email. Lockout with exponential backoff (1, 2, 4… up to 60 min) after 5 failures. Same response and timing for unknown emails.                                                                                            |
| Session hijack            | 256-bit random token, only its SHA-256 stored. Cookie `__Host-orbio_session`: `HttpOnly; Secure; SameSite=Strict; Path=/`. A new token on login, on MFA completion and on password change. Idle 30 min, absolute 12 h. Step-up re-auth for security changes.                                                                                            |
| CSRF                      | SameSite=Strict, plus a synchronizer token bound to the session (`X-CSRF-Token`), plus an `Origin`/`Sec-Fetch-Site` check on every unsafe method.                                                                                                                                                                                                       |
| CORS                      | No cross-origin access. No `Access-Control-Allow-Origin` is ever sent.                                                                                                                                                                                                                                                                                  |
| XSS / clickjacking        | Nonce-based CSP set in `proxy.ts` (`script-src 'nonce-…' 'strict-dynamic'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'`). HSTS (2 years, preload-ready), `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, a restrictive `Permissions-Policy`, COOP/CORP. The API sends its own strict headers too. |
| Injection                 | SQL only through sqlc. Every request body is validated by Huma/JSON Schema with size limits. Unknown fields are rejected.                                                                                                                                                                                                                               |
| Agent abuse               | Root is reachable only via typed gRPC methods. Peer-credential check. No shell anywhere. `execsafe` (for later phases) allows only fixed absolute binary paths with argument arrays and a scrubbed environment. A Semgrep rule fails CI on any `exec.Command` call outside `execsafe` and on any `sh -c`.                                               |
| TOTP replay               | `last_used_step` stored; ±1 step tolerance.                                                                                                                                                                                                                                                                                                             |
| Secrets at rest           | AES-256-GCM envelope encryption with the master key outside the DB. A slog redaction handler covers known secret fields. Tokens never appear in URLs; the reset token is in the URL fragment and sent by POST.                                                                                                                                          |
| Audit tampering           | Append-only by DB permissions and a trigger, plus a hash chain and a verification command (`orbiopanel-api audit verify`).                                                                                                                                                                                                                              |
| Privilege                 | Web and API never run as root. systemd units use `NoNewPrivileges`, `ProtectSystem=strict`, `PrivateTmp`, `CapabilityBoundingSet=` (empty for web/api), `RestrictAddressFamilies`, `SystemCallFilter=@system-service`.                                                                                                                                  |
| Supply chain              | Lockfiles committed, `pnpm install --frozen-lockfile`, Go `go.sum`, pinned GitHub Actions by SHA, govulncheck, pnpm audit, gosec (via golangci-lint), Semgrep, Trivy (filesystem scan now; images from Phase 1).                                                                                                                                        |

SECURITY.md (threat model in STRIDE form, mapped to these controls) is written in Phase 0 and updated every phase.

---

## 8. Front-end foundation

- **Design tokens** in `packages/ui` as CSS variables (zinc neutrals, one accent, status colours used only for status), Tailwind v4 `@theme`, `rounded-xl`, soft shadows, 1px subtle borders. Light, dark and system themes via next-themes (with a CSP nonce). Contrast is checked by an automated test (axe in Playwright) for both themes.
- **Fonts:** Inter and JetBrains Mono through `next/font`, self-hosted at build time, so there are no requests to Google at runtime.
- **Shell:** collapsible sidebar with the 14 sections (a drawer on mobile), top bar with a Ctrl+K command palette (shadcn `Command`; navigation and actions), theme toggle, notifications popover and profile menu.
- **Shared patterns built in Phase 0** and used by every later page: `DataTable` (TanStack Table v9: search, filters, bulk actions, empty state, skeleton), `ConfirmDestructive` dialog (type the name to confirm), `SideSheetForm` (RHF + Zod), `Wizard`, `JobProgress` (WebSocket logs in JetBrains Mono), toasts.
- **Working screens in Phase 0:** login, 2FA challenge, forgot/reset password, dashboard (real system info, recent activity, notifications), Settings → Account / Security (password, TOTP setup with QR, backup codes, passkeys) / Sessions (list + revoke) / Login history. Admin → Diagnostics (runs the job with live logs, which proves the WebSocket + Asynq + agent pipeline end to end).
- **i18n:** every string goes through next-intl, in `en.json` and `hi.json`. I'll write the Hindi strings, but please have a native speaker review them.
- **Performance budget:** Server Components by default, client components only where interaction needs them. Monaco, xterm and Recharts are loaded with `next/dynamic` (none of them are needed in Phase 0). Lighthouse is checked on the dashboard and login pages; target 90+.

---

## 9. Tests in Phase 0

| Layer             | What                                                                                                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Go unit           | validators (email, password policy), Argon2id round-trip, TOTP window and replay, session rotation, CSRF, rate-limit/lockout maths, the `authz` policy table (every role × every action), secret envelope encryption, audit redactor                      |
| Go fuzz           | email/username validators, `pathsafe` resolver, the audit redactor                                                                                                                                                                                        |
| Go integration    | testcontainers-go with Postgres 17 + Redis: full login → MFA → session → revoke flows; the append-only trigger rejects UPDATE/DELETE; the audit hash chain verifies                                                                                       |
| Agent integration | starts the agent on a temp socket: an allowed uid gets `SystemInfo`; a wrong uid is rejected; an unknown method is rejected                                                                                                                               |
| Web unit          | Vitest: form schemas, theme toggle, command palette filtering                                                                                                                                                                                             |
| E2E               | Playwright: login with password; login + TOTP; backup code; passkey (Chromium virtual authenticator); revoke session; lockout after repeated failures; theme switch; Hindi locale; diagnostics job streams logs; axe accessibility scan in light and dark |
| Contract          | CI fails if `openapi.json` or the generated TS types are stale, or if buf finds breaking proto changes                                                                                                                                                    |

---

## 10. Phase 0 delivery order (each step is one or a few commits)

1. Repo init, workspace, Turborepo, shared configs, CI skeleton, `compose.dev.yaml`.
2. `packages/proto` + agent with the `SystemInfo` command + peer-cred interceptor + its tests.
3. API skeleton: config, chi + Huma, middleware stack, `/healthz`, OpenAPI export, agent client.
4. DB: migrations, sqlc queries, DB roles, audit trigger + hash chain.
5. Auth: passwords, sessions, CSRF, rate limits, lockout, reset email.
6. 2FA: TOTP, backup codes, passkeys, step-up.
7. Jobs: Asynq worker, `jobs`/`job_logs`, WebSocket stream, diagnostics job.
8. Web: tokens, theme, fonts, shell, command palette, i18n, shared components.
9. Web: auth screens, dashboard, settings/security/sessions, admin diagnostics.
10. Tests (written alongside each step, completed here) + Playwright, then SECURITY.md, README.md and the security checklist run. **Stop for your review.**

---

## 11. Later phases: things Phase 0 already prepares for

- **Phase 1:** a `hosting_accounts` table (one Linux user + container network per customer, `owner_id`) and `sites`, `domains`, `certificates`, `databases`, `cron_jobs`. New agent commands are added to the `.proto` one at a time, each with integration tests.
- **Phase 5:** `servers` (multi-server, the agent over mTLS with pinned certs), `packages`, `subscriptions`, `invoices`, `branding`. `users.parent_id` already models resellers.
- **API keys** (rate-limited per the brief) arrive with the public API, planned for Phase 5. Tell me if you want them earlier.

---

## 12. Commands that change this machine

Done so far (inside the project or your user profile only):

- `pnpm install` (project `node_modules`) and Playwright's Chromium (in your user profile).
- Go 1.27.4, golangci-lint, govulncheck and Semgrep, all unpacked into a **temporary folder**: nothing installed system-wide, no PATH changes.

Not run yet; each needs your go-ahead, and I'll explain it first:

- D1: install **WSL2 Ubuntu 24.04**, or use Docker Desktop (already on this PC) for the Linux services.
- `docker compose -f deploy/compose.dev.yaml up -d` (Postgres, Redis and Mailpit containers, bound to 127.0.0.1 only), then the integration and end-to-end tests.
- Install Go, sqlc, buf and the other tools permanently (pinned versions).

---

## 13. Phase 0 as built: changes from this plan

Everything else was built as planned above.

| #   | Change                                                                                                                                                                                        | Why                                                                                                                                                                                       |
| --- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| C1  | **TypeScript 6.0.3**, not 7.0.2.                                                                                                                                                              | The TypeScript 7 package does not include the classic compiler API that typescript-eslint uses, and eslint-config-next 16.5.1 requires TypeScript below 6.1. Revisit when both support 7. |
| C2  | **Backup codes are stored as HMAC-SHA256** with a key derived from the master key, not Argon2id.                                                                                              | The key lives outside the database, so a database leak alone cannot test guesses; checking ten codes stays fast and does not compete with the Argon2id concurrency limit.                 |
| C3  | **Passkeys are stored as one `credential jsonb` column** (the go-webauthn credential record), plus `name`, `created_at` and `last_used_at`.                                                   | Keeps every flag the library needs (backup state, attestation, transports) without one column per field.                                                                                  |
| C4  | API on **127.0.0.1:8081**; a small **dev proxy on :8080** routes `/api` and `/ws` to the API and the rest to Next.js.                                                                         | Same one-origin layout as Caddy in production, so cookies and CSRF behave the same in development.                                                                                        |
| C5  | In development **the agent runs as your own user**, not root.                                                                                                                                 | Phase 0 commands only read `/proc`. Production still runs it as root under systemd.                                                                                                       |
| C6  | Go **integration tests use the dev Docker Compose services**, not testcontainers-go.                                                                                                          | One less dependency; CI and developers test against the same containers.                                                                                                                  |
| C7  | Next.js **`output: "standalone"`**.                                                                                                                                                           | Lets systemd run `node server.js` without the whole `node_modules`.                                                                                                                       |
| C8  | Added **`server-only`** (0.0.1).                                                                                                                                                              | A build error if the server-side API client is ever imported into browser code.                                                                                                           |
| C9  | Added **`get-nonce`** (1.0.1) as a direct dependency (already in the lockfile through Radix).                                                                                                 | Radix's scroll lock injects `<style>` tags; `setNonce` gives them the CSP nonce. The e2e CSP test found this.                                                                             |
| C10 | The production CSP allows **two exact style hashes**: Sonner's stylesheet and the empty stylesheet.                                                                                           | Sonner inserts its CSS without a nonce. A unit test recomputes the hash from the installed package, so an upgrade cannot silently break toasts.                                           |
| C11 | **Status colours** (destructive, success, warning, info) are darker in light mode and the destructive red lighter in dark mode than Tailwind's defaults; destructive hover tints are lighter. | The axe scan found the red at 4.49:1. `deploy/scripts/check-contrast.py` now checks every token pair, including text on tinted badges and hover states (lowest 4.74:1), in `make lint`.   |
| C12 | **Semgrep self-test** (`deploy/semgrep-selftest/`): every rule must fire on a known-bad example.                                                                                              | Shows the rules actually work, and catches a rule that silently stops matching after an upgrade.                                                                                          |
| C13 | Upgraded **golang.org/x/net to 0.63.0 and x/crypto to 0.60.0** in the agent and proto modules.                                                                                                | An OSV check flagged older versions in the module graph. None of the affected packages were built into our code.                                                                          |
| C14 | **Development so far ran on Windows**, with Go 1.27.4 unpacked into a temporary folder, because WSL Ubuntu (D1) is not installed.                                                             | Everything that runs on Windows was run. The Linux-only agent tests, the Go integration tests and the full Playwright suite run first in CI or once WSL is set up.                        |

**Open question for you: Node.js 26.** D14 chose Node 24 LTS for its longer support window. Node 26 has since become LTS (26.14.0) and is now the release with the longest support. CI uses 24.23.0 as approved; I can switch CI and production to 26 if you agree.
