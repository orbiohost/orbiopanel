# Orbiopanel — PLAN.md

Status: **Phase 0 built and running (WSL Ubuntu 24.04). Phase 1 approved 2026-12-09; Phase 1a steps 1–4 done (see §14.9, changes in §14.11).** What changed from the Phase 0 plan while building it is in §13.

§1–§13 cover Phase 0 and sketch later phases only where Phase 0 decisions affect them (tenancy, agent protocol, deployment). Each later phase gets its own plan section before work starts: Phase 1 is §14.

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
   ├─ systemd/                     # orbiopanel-{web,api,worker,agent}.service with hardening,
   │                               # caddy.service.d/ (Caddy runs the agent's config; P1-C17)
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

---

## 14. Phase 1 plan: core hosting

Scope from the brief: **sites, domains, OpenLiteSpeed, SSL, WordPress + LiteSpeed Cache, PHP versions, databases, file manager, terminal, cron, stats.**

This is the first phase where the root agent changes the server (Linux users, containers, files, web server and certificate config), so most of the design below is about keeping each of those changes narrow, typed and reversible.

### 14.1 Decisions I need from you

Same as §1: reply "approve all", or change any by number.

| #      | Decision                                          | Recommendation                                                                                                                                                                                                                                                                                                                                                                                                                                          | Alternatives                                                                    | Why                                                                                                                                                                                                        |
| ------ | ------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| P1-D1  | **Unit of isolation**                             | A **hosting account** = one Linux user (`h_<name>`, uid ≥ 20000, home `/srv/orbiopanel/accounts/<name>`) **+ one OpenLiteSpeed container per account** that serves all of that account's sites, on the account's own Docker network                                                                                                                                                                                                                     | One shared host OpenLiteSpeed with suEXEC per user (the CyberPanel model)       | Matches D13 ("Docker only for customer sites") and §11. One customer's compromised PHP cannot read another's files or exhaust the whole server's PHP workers. Costs about 40–80 MB of RAM per account.     |
| P1-D2  | **Container hardening**                           | Runs as the account's uid (never root inside), `cap-drop ALL`, `no-new-privileges`, read-only root filesystem with only the account home and a tmpfs writable, Docker's default seccomp profile, memory/CPU/PIDs limits, no inter-container traffic, outbound internet allowed (WordPress updates need it)                                                                                                                                              | Outbound blocked by default                                                     | Strong defaults without breaking WordPress.                                                                                                                                                                |
| P1-D3  | **How the agent drives Docker**                   | The **Docker Engine API over its Unix socket** (official Go SDK), from the agent only. The API and worker never touch Docker.                                                                                                                                                                                                                                                                                                                           | Running the `docker` CLI through `execsafe`                                     | Typed calls, no command-line parsing, and the Docker socket stays root-only.                                                                                                                               |
| P1-D4  | **TLS and the edge**                              | **Caddy stays the only public listener** (80/443). It terminates TLS and proxies each domain to its account's container on a loopback port. The agent writes Caddy config **per domain** through Caddy's admin API on a Unix socket. Certificates come from **Let's Encrypt** (HTTP-01 / TLS-ALPN, ZeroSSL as fallback). Uploading your own certificate is supported.                                                                                   | Caddy **on-demand TLS** with an "ask" endpoint; OpenLiteSpeed doing its own TLS | Explicit per-domain config means a certificate is only requested for a domain someone added, and every failure shows up on that domain in the panel. On-demand TLS hides issuance until the first visitor. |
| P1-D5  | **Domain check before SSL**                       | Before asking for a certificate, the worker checks that the domain's A/AAAA records point to this server, and shows the exact records to set if not. Wildcards wait for the DNS manager (Phase 3, DNS-01).                                                                                                                                                                                                                                              | Request blindly and retry                                                       | Avoids burning Let's Encrypt rate limits on domains that cannot validate.                                                                                                                                  |
| P1-D6  | **PHP versions**                                  | Our own container images, **one per PHP version** (OpenLiteSpeed + lsphp from the LiteSpeed repository), built from Dockerfiles in this repo, pinned by digest and scanned by Trivy in CI. Phase 1 ships **every PHP version that still gets security fixes on the day we build** (checked then; I will not ship an end-of-life version by default). Switching a site's version restarts its container only.                                            | Using a public OpenLiteSpeed image                                              | We control what is inside, the images can be scanned, and PHP extensions are the same on every server.                                                                                                     |
| P1-D7  | **Customer databases**                            | **MariaDB (current LTS) on the host** from MariaDB's apt repository, separate from the panel's PostgreSQL. Each account gets database names and users prefixed `<account>_`, with grants only on its own databases. Containers reach it on a socket mounted into the container, not over TCP. A minimal phpMyAdmin is **not** included in Phase 1 (see P1-D12).                                                                                         | MariaDB per account container; MySQL 8                                          | WordPress needs MySQL/MariaDB. One shared instance uses far less memory than one per account, and prefix-scoped grants are the standard isolation.                                                         |
| P1-D8  | **WordPress install**                             | A one-click wizard that runs **WP-CLI inside the account's container** (pinned version, checksum verified), installs WordPress with `core verify-checksums`, then **LiteSpeed Cache** from wordpress.org, and turns on its OpenLiteSpeed integration. Admin password is generated and shown once. Toolkit actions in Phase 1: install, list, update core/plugins/themes, LSCache on/off, purge cache.                                                   | Staging/cloning in Phase 1                                                      | Covers what the brief names. Staging and cloning are larger and fit Phase 3 next to backups.                                                                                                               |
| P1-D9  | **File manager**                                  | Browse, upload (chunked, size-limited), download, create, rename, move, delete (to a per-account trash, kept 7 days), change permissions, edit text files in **Monaco** (up to 5 MB), zip/unzip with zip-slip and zip-bomb limits. Every path goes through the agent's `pathsafe` (`openat2` `RESOLVE_BENEATH`) and the agent **acts as the account's uid**, never as root, for file I/O.                                                               | Running file operations inside the container                                    | Uses the code Phase 0 already fuzz-tests, and a bug cannot touch files outside the account even if path checks were bypassed, because the operating system enforces the uid.                               |
| P1-D10 | **Web terminal**                                  | A shell **inside the account's container only**, as the account's uid (xterm.js ↔ WebSocket ↔ API ↔ agent gRPC stream ↔ container exec). Needs step-up re-auth, closes after 15 min idle, and start/stop/duration are audited (keystrokes are not recorded). **No root or host shell in the panel**; admins use SSH for the host.                                                                                                                       | Host shell for admins                                                           | A browser host root shell would make any panel session compromise a full server compromise. Account shells are boxed by the container.                                                                     |
| P1-D11 | **Cron**                                          | Jobs are stored in the database and run **inside the account's container** by **supercronic** (a cron runner for containers), from a crontab file the agent writes. Schedule is validated server-side; output of the last 20 runs is kept per job; failures can notify.                                                                                                                                                                                 | Host crontab per Linux user                                                     | Cron jobs get exactly the same isolation as the website, and nothing new runs on the host.                                                                                                                 |
| P1-D12 | **phpMyAdmin**                                    | **Not in Phase 1.** The panel itself covers create/delete database, users, grants, password reset, size, and import/export of `.sql` (export streams through a job). A built-in SQL browser or a sandboxed phpMyAdmin can follow in Phase 3.                                                                                                                                                                                                            | Ship phpMyAdmin now                                                             | phpMyAdmin is a large, frequently attacked surface; it deserves its own hardened setup (own container, panel SSO, no direct login).                                                                        |
| P1-D13 | **Stats (changes §6's note about node-exporter)** | **No node-exporter or Prometheus.** The agent reads host metrics from `/proc` and per-account usage from each container's cgroup (CPU, RAM, disk I/O, network). The worker stores a sample every minute in PostgreSQL, rolls them up to 5-minute and hourly points, and keeps 7 days / 30 days / 13 months. Per-site requests and bandwidth come from Caddy's JSON access logs. Disk usage per account is measured hourly. Charts use Recharts.         | node-exporter + Prometheus, as §6 suggested                                     | Two fewer services to install, secure and update; everything we need is already in `/proc`, cgroups and Caddy's logs. Prometheus can be added later for people who want Grafana.                           |
| P1-D14 | **Who can create what**                           | **Admin** creates hosting accounts and assigns them to a user. A **user** manages sites, domains, databases, files, cron and WordPress **in their own accounts**. **Resellers** get the same rights over their users' accounts (the model is already in `authz`; reseller screens are Phase 5). Quotas in Phase 1: per-account limits on sites, databases, CPU, RAM and disk (disk is measured and warned at 90%, enforced from Phase 5 with packages). | Users create their own hosting accounts                                         | Keeps provisioning (which costs server resources) with the admin until packages and billing exist.                                                                                                         |
| P1-D15 | **Development and CI environment**                | In WSL, the dev agent runs **as root through `sudo`**, confined to `/srv/orbiopanel-dev`, with Caddy, MariaDB and the site containers in Docker. The Phase 0 "agent as your own user" mode (C5) stays for UI-only work. CI's Ubuntu runners have root and Docker, so the same integration tests run there.                                                                                                                                              | A full VM (Multipass/Vagrant) for agent tests                                   | Phase 1 commands need real `useradd`, `chown` and Docker; running them as root inside the WSL distro is the cheapest real environment, and the distro can be reset if something goes wrong.                |
| P1-D16 | **Delivery: split into 1a and 1b**                | **1a**: accounts, sites, domains, OpenLiteSpeed, PHP, SSL, file manager. **Stop for review.** **1b**: databases, WordPress, terminal, cron, stats. **Stop for review.**                                                                                                                                                                                                                                                                                 | One big Phase 1                                                                 | Each half is usable on its own and keeps reviews a reasonable size. 1a is what everything in 1b depends on.                                                                                                |

Also still open from Phase 0: **Node.js 26** (see the end of §13).

**P1-D17 (decided 2026-12-09: option a): the code editor.** Monaco cannot run under the production CSP without loosening `style-src`. Options were (a) **CodeMirror 6**, which takes a CSP nonce (`EditorView.cspNonce`); (b) Monaco with a script that adds our nonce to its `<style>` elements; (c) allowing `'unsafe-inline'` styles. You chose (a); built in step 6 (P1-C35).

**P1-D20 (decided 2026-12-10: option a): the terminal under the CSP.** xterm.js 6.0.0 adds three `<style>` elements with changing content and has no nonce option, so the production CSP blocks them (§14.6 stop rule). Options were (a) **a pinned `pnpm patch`** that puts our nonce on them, with a test that fails if an upgrade drops it; (b) `'unsafe-inline'` in `style-src-elem`; (c) intercepting `appendChild` at run time. You chose (a); built in step 9 (P1-C49, `patches/README.md`).

**P1-D18 (option a, done 2026-12-09): account capacity.** Each account has its own Docker bridge network (P1-D2), and Docker's default address pools hold only about 30 networks, so a server stopped creating accounts at about 30 (found by the step 6 container tests). Done: `deploy/docker/daemon.json` gives Docker `10.89.0.0/16` in `/28` blocks (4,096 networks), with install steps in `deploy/docker/README.md`; the agent now reports the problem as `network_pool_exhausted` ("no network addresses left for another account") instead of a generic failure. Not yet done: applying the setting to Docker Desktop on this machine (changes your Docker settings; needs your OK). Options (b) uid-derived subnets and (c) one shared network were not needed.

**P1-D19 (open, needs your decision before Phase 1a ships): proving container isolation.** On Docker Desktop (development here), one account's PHP reached another account's container directly. Docker Desktop networks containers inside its own VM, so this says nothing certain about the Docker Engine production uses. The new test (`TestLinuxContainersCannotReachEachOther`) runs in CI on Docker Engine, but nothing has been pushed yet. Option (b), trusting `X-Forwarded-For` only from the network gateway, **was tried and does not work:** traffic between Docker networks is rewritten (NAT) to come from the target network's gateway, the same address as Caddy's, so a neighbour that can connect at all is believed. Shown with real containers on 2026-12-09 and reverted. Remaining: **(a)** push `phase-1a` so CI runs the test on Docker Engine (needs your OK: it publishes the branch); **(c)** if Docker Engine also fails, the agent adds a firewall rule (`DOCKER-USER` chain) that drops traffic between account networks; that rule would then be the protection, with the test proving it.

### 14.2 Architecture additions

```
Browser ─HTTPS─► Caddy :443 ──(per-domain route, TLS)──► 127.0.0.1:<port> ─► ols-<account> container
                  │                                         (OpenLiteSpeed + lsphp, uid h_<account>,
                  │                                          /srv/orbiopanel/accounts/<account> mounted,
                  │                                          MariaDB socket mounted, supercronic)
                  └─ /api, /ws ─► orbiopanel-api ─► worker ─gRPC─► orbiopanel-agent (root)
                                                                     ├─ Docker Engine API (unix socket)
                                                                     ├─ Caddy admin API (unix socket)
                                                                     ├─ MariaDB (unix socket, admin user)
                                                                     └─ files as account uid (pathsafe)
```

- **Every state change is a job.** Creating an account, a site, a certificate, a WordPress install: the API validates, writes the desired state to PostgreSQL, enqueues a job and returns `202 {job_id}`. The worker calls agent RPCs step by step and streams progress through the existing `JobProgress` WebSocket. The UI shows the same live log Phase 0's diagnostics job uses.
- **Desired state lives in PostgreSQL; the agent holds none.** A `reconcile` job (on demand, at start-up and nightly) compares the database to the server (users, containers, Caddy routes) and repairs drift, so a half-finished job or a reboot does not leave orphans.
- **Every agent RPC is idempotent** (create-if-missing, delete-if-present), so a retried job step is safe.

### 14.3 Data model additions

```sql
hosting_accounts
  id uuid pk, owner_id → users not null, name text unique  -- [a-z][a-z0-9]{2,15}, also the Linux user suffix
  linux_uid int unique, status text  -- provisioning | active | suspended | deleting | error
  php_default text, limits jsonb     -- {sites, databases, cpu_millis, memory_mb, disk_mb}
  container_port int unique          -- loopback port Caddy proxies to
  created_at, updated_at

sites
  id uuid pk, account_id → hosting_accounts, primary_domain_id → domains null,
  doc_root text                       -- relative to the account home, validated by pathsafe rules
  php_version text, kind text         -- static | php | wordpress
  status text, created_at, updated_at

domains
  id uuid pk, site_id → sites, name citext unique   -- IDNA-normalised, validated (validate pkg, fuzzed)
  is_primary bool, redirect_to_primary bool, www_mode text   -- none | add | redirect
  dns_check jsonb, dns_checked_at   -- last A/AAAA check result
  created_at

certificates
  id uuid pk, domain_id → domains unique, source text   -- acme | uploaded
  status text   -- pending | issued | failed | expiring | expired
  not_before, not_after, issuer text, last_error text,
  uploaded_cert_enc / uploaded_key_enc bytea null, key_version int   -- AES-GCM, like TOTP secrets
  updated_at

customer_databases
  id uuid pk, account_id → hosting_accounts, name text unique (prefixed), size_bytes bigint, created_at
customer_db_users
  id uuid pk, account_id, name text unique (prefixed), created_at   -- passwords never stored: shown once
customer_db_grants
  db_id, db_user_id, privileges text  -- all | read_only

wordpress_installs
  id uuid pk, site_id → sites unique, path text, version text, lscache_enabled bool,
  admin_user text, last_scan jsonb, created_at, updated_at

cron_jobs
  id uuid pk, account_id, schedule text, command text, enabled bool,
  notify_on_failure bool, created_at, updated_at
cron_runs
  id bigint pk, cron_job_id, started_at, finished_at, exit_code int, output text  -- capped 64 KB, last 20 kept

metric_samples        -- partitioned by day; retention by dropping partitions
  at timestamptz, scope text (host|account|site), scope_id uuid null, metric text, value double
metric_rollups_5m / metric_rollups_1h  -- same shape plus min/max/avg

terminal_sessions
  id uuid pk, account_id, user_id, started_at, ended_at, end_reason text, ip inet
```

All new customer tables carry `owner_id` through `hosting_accounts`, and every handler checks it through `authz.Can`. New authz actions (each with rows in the existing role × action test table): `account.{create,read,update,suspend,delete}`, `site.*`, `domain.*`, `cert.*`, `db.*`, `wp.*`, `file.{read,write}`, `terminal.open`, `cron.*`, `stats.read`.

### 14.4 Agent contract additions

One RPC at a time, each with an integration test and a SECURITY.md entry (§11). Every request carries `RequestMeta`, an account name validated again inside the agent, and only typed fields, never free-form command lines.

| Area      | RPCs                                                                                                                                                                                        |
| --------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Accounts  | `EnsureAccount` (Linux user, home, permissions, Docker network), `DeleteAccount`, `SetAccountSuspended`                                                                                     |
| Runtime   | `EnsureAccountContainer` (image for PHP version, limits, mounts), `RestartAccountContainer`, `RemoveAccountContainer`, `WriteVhosts` (OpenLiteSpeed vhost files from a typed list of sites) |
| Edge      | `UpsertCaddyRoute`, `DeleteCaddyRoute`, `GetCertificateStatus`, `InstallUploadedCertificate`                                                                                                |
| Files     | `ListDir`, `Stat`, `ReadFile` (stream), `WriteFile` (stream), `Mkdir`, `Rename`, `Trash`, `Restore`, `Chmod`, `Archive`, `Extract`                                                          |
| Databases | `EnsureDatabase`, `DropDatabase`, `EnsureDbUser`, `DropDbUser`, `SetGrants`, `SetDbUserPassword`, `DatabaseSizes`, `ExportDatabase` (stream), `ImportDatabase` (stream)                     |
| WordPress | `WpInstall`, `WpUpdate`, `WpList`, `WpLsCache` (typed actions; WP-CLI arguments are built in the agent, never passed through)                                                               |
| Terminal  | `OpenShell` (bidirectional stream: input, resize, output)                                                                                                                                   |
| Cron      | `WriteCrontab` (typed list of jobs), `CronRunResults`                                                                                                                                       |
| Stats     | `HostMetrics`, `AccountMetrics`, `DiskUsage`, `EdgeTraffic`                                                                                                                                 |
| Repair    | `Inventory` (users, containers, routes the agent can see, for `reconcile`)                                                                                                                  |

`execsafe` (planned in §4, not yet built) is created in 1a for the few binaries the agent must run on the host (`useradd` and `userdel`; ownership and permissions use syscalls, not binaries): fixed absolute paths, argument arrays, scrubbed environment, timeouts and output caps. The Semgrep rule from Phase 0 already fails CI on `exec.Command` anywhere else.

### 14.5 API additions (base `/api/v1`, same conventions as §6)

- `GET/POST /accounts`, `GET/PATCH/DELETE /accounts/{id}`, `POST /accounts/{id}/suspend|resume`
- `GET/POST /accounts/{id}/sites`, `GET/PATCH/DELETE /sites/{id}`, `POST /sites/{id}/php` (switch version)
- `GET/POST /sites/{id}/domains`, `PATCH/DELETE /domains/{id}`, `POST /domains/{id}/dns-check`
- `GET /domains/{id}/certificate`, `POST /domains/{id}/certificate/issue|renew`, `PUT /domains/{id}/certificate` (upload)
- `GET /accounts/{id}/files?path=`, `GET /accounts/{id}/files/content?path=`, `PUT` same (edit), `POST /accounts/{id}/files/upload` (chunked), `POST /accounts/{id}/files/ops` (mkdir, rename, move, trash, restore, chmod, zip, unzip)
- `GET/POST /accounts/{id}/databases`, `DELETE /databases/{id}`, `GET/POST /accounts/{id}/db-users`, `POST /db-users/{id}/password`, `PUT /databases/{id}/grants`, `POST /databases/{id}/export|import`
- `POST /sites/{id}/wordpress` (install), `GET /sites/{id}/wordpress`, `POST /sites/{id}/wordpress/update|lscache|purge`
- `GET/POST /accounts/{id}/cron`, `PATCH/DELETE /cron/{id}`, `GET /cron/{id}/runs`
- `GET /stats/host`, `GET /accounts/{id}/stats`, `GET /sites/{id}/stats` (`?range=1h|24h|7d|30d`)
- WebSocket `/ws/v1/accounts/{id}/terminal` (step-up required; same Origin and session checks as `/ws/v1/jobs`)

Rate limits: uploads, terminal opens, certificate issuance and WordPress installs get their own buckets.

### 14.6 Front end

Replaces the "Available in Phase 1" empty states for **Sites, WordPress, Databases, Files, Terminal, Cron** and the dashboard charts, using the Phase 0 patterns (`DataTable`, `SideSheetForm`, `Wizard`, `ConfirmDestructive`, `JobProgress`). New: an account switcher in the top bar, a **site detail page** (domains, SSL, PHP, WordPress, stats tabs), the **file manager** (tree + table + Monaco, loaded with `next/dynamic`), the **terminal** (xterm.js, `next/dynamic`), and **Admin → Hosting accounts**. All strings in `en.json` and `hi.json`. Monaco and xterm must work under the strict CSP without `unsafe-eval`; if either needs a CSP change, I will stop and tell you rather than loosen it quietly.

### 14.7 Security additions (SECURITY.md is updated in each step)

| Risk                                   | Control                                                                                                                                                                                                                                       |
| -------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| One customer attacking another         | Separate uid, container, Docker network and database grants per account; no inter-container traffic; home directories `0710` with Caddy and the container as the only other readers.                                                          |
| Path traversal / symlink tricks        | `pathsafe` with `openat2` `RESOLVE_BENEATH` and `RESOLVE_NO_MAGICLINKS`, plus file I/O as the account uid, so the kernel refuses anything outside the home even if a check is wrong. Archive extraction limits entries, total size and ratio. |
| Command injection via names/paths      | Only typed RPC fields; names validated in the API **and** again in the agent; WP-CLI, MariaDB and Caddy are driven with argument arrays or their APIs, never a shell.                                                                         |
| Container escape                       | Non-root uid, no capabilities, no-new-privileges, read-only rootfs, seccomp default, resource limits, images scanned by Trivy in CI and rebuilt weekly.                                                                                       |
| Certificate abuse / rate-limit burning | Certificates only for domains in the database, after the DNS check; per-account issuance rate limit.                                                                                                                                          |
| Terminal misuse                        | Container-only, step-up, idle timeout, audited sessions, one open terminal per user per account.                                                                                                                                              |
| Secrets                                | Database user passwords and WordPress admin passwords are shown once and never stored. Uploaded private keys are encrypted with the master key, like TOTP secrets.                                                                            |
| Resource exhaustion                    | Container CPU/RAM/PID limits; upload size limits; job concurrency limits per account.                                                                                                                                                         |

### 14.8 Tests

Each step ships with its tests, as in Phase 0: authz table rows for every new action; fuzzing for domain names, cron schedules, database names and archive entry paths; agent integration tests (as root in CI) for each RPC, including "wrong account cannot reach another account's path" and "container cannot reach another container"; Go integration tests for every API flow against the dev services; Playwright for create account → create site → add domain → (staging ACME against a local Pebble test CA, so CI never calls Let's Encrypt) → file manager edit → WordPress install → terminal → cron; axe scans of every new screen in both themes.

### 14.9 Delivery order

**Phase 1a**

1. `execsafe`; agent `EnsureAccount`/`DeleteAccount`; `hosting_accounts`; reconcile job skeleton; Admin → Hosting accounts screen. **Done 2026-12-09.**
2. PHP/OpenLiteSpeed image Dockerfiles + CI build and Trivy scan; `EnsureAccountContainer`, `WriteVhosts`. **Done 2026-12-09** (as `EnsureAccountRuntime`/`RemoveAccountRuntime`; see §14.11).
3. Sites and domains (API, UI, DNS check). **Done 2026-12-09** (see §14.11, P1-C9 to P1-C16).
4. Caddy routes and certificates (Pebble in dev/CI, Let's Encrypt in production), certificate upload, expiry notifications. **Done 2026-12-09** (see §14.11, P1-C17 to P1-C26).
5. File manager (agent file RPCs, chunked uploads, Monaco). **Done 2026-12-09**, with CodeMirror 6 in place of Monaco (P1-D17; see §14.11, P1-C27 to P1-C35).
6. Tests completed, SECURITY.md and the security checklist. **Stop for your review.** **Done 2026-12-09** (see P1-C36 and P1-C37; SECURITY.md "Phase 1a results"). Open before 1a ships: P1-D19 (P1-D18 done apart from this machine's Docker Desktop setting).

**Phase 1b**

7. MariaDB setup, database RPCs, Databases screen, import/export jobs. **Done 2026-12-10** (see §14.11, P1-C38 to P1-C43).
8. WordPress wizard and toolkit, LiteSpeed Cache. **Done 2026-12-10** (see §14.11, P1-C44 to P1-C48).
9. Terminal. **Done 2026-12-10** (P1-D20; see §14.11, P1-C49 to P1-C54).
10. Cron with supercronic and run history. **Done 2026-12-10** (see §14.11, P1-C55 to P1-C60).
11. Stats collection, rollups and dashboard/site charts. **Done 2026-12-10** (see §14.11, P1-C61 to P1-C66).
12. Tests completed, SECURITY.md, README and the security checklist. **Stop for your review.** **Done 2026-12-10** (SECURITY.md "Phase 1b results"). Open before Phase 1 ships: P1-D19, outbound traffic from account containers, disk quotas (see SECURITY.md, known gaps).

### 14.10 Commands that will change this machine (each needs your go-ahead when we reach it)

- Install **Caddy** and **MariaDB** for development as Docker containers (bound to 127.0.0.1), added to `deploy/compose.dev.yaml`.
- Build the PHP/OpenLiteSpeed images locally.
- Run the dev agent as **root** inside the WSL Ubuntu distro (P1-D15); it creates Linux users and folders only under `/srv/orbiopanel-dev`.
- Install **sqlc and buf** in WSL (needed from step 1 for code generation).

### 14.11 Phase 1 as built: changes from this plan

| #      | Change                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | Why                                                                                                                                                                                                       |
| ------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| P1-C1  | **One site image with every supported PHP version** (`deploy/images/ols`, ~160 MB compressed for 8.3–8.6), not one image per version (P1-D6). Each site still picks its own PHP version; the container starts one `lsphp` per version its sites use.                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | Sites in one account can use different PHP versions without a second container, and there is one image to build, scan and roll out.                                                                       |
| P1-C2  | **PHP 8.2 is not shipped.** The image has 8.3, 8.4, 8.5 and 8.6; new accounts default to 8.4.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | 8.2's security support ends on 2026-12-31, three weeks after this was built (P1-D6: no version that is about to lose security fixes).                                                                     |
| P1-C3  | **`EnsureAccountContainer` and `WriteVhosts` are one RPC, `EnsureAccountRuntime`,** plus `RemoveAccountRuntime`. It takes the complete desired state (port, limits, sites, suspended) and recreates the container when anything changed.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | One idempotent call is simpler to retry and to reconcile than two that can disagree. OpenLiteSpeed reads its config at start, so a config change needs a restart anyway.                                  |
| P1-C4  | **PHP runs in LSAPI "detached" mode**, started by the image's own start script; OpenLiteSpeed only connects to the sockets.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       | OpenLiteSpeed starts PHP through its CGI daemon, which needs root. Detached mode keeps everything in the container as the account uid (P1-D2).                                                            |
| P1-C5  | **OpenLiteSpeed's admin console** is removed from the image, but an admin listener on the container's own `127.0.0.1:7080` remains, with every client denied.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | OpenLiteSpeed refuses to start without an admin listener. It is never published, and the console's files are gone.                                                                                        |
| P1-C6  | The container gets **its own `/etc/passwd` and `/etc/group`** (read-only mounts naming the account uid `site`).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | OpenLiteSpeed refuses to start when its configured user has no name.                                                                                                                                      |
| P1-C7  | Account ports come from a sequence in **30000–59999** (was 20000–59999 in the table definition).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | Keeps them clear of the uid range so a port and a uid are never confused in logs.                                                                                                                         |
| P1-C8  | Added **`github.com/moby/moby/client` v0.6.3** (and its `api` v1.57.0) to the agent, as P1-D3 planned. It brings OpenTelemetry interfaces and a few small modules with it.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | The official, typed Engine API client.                                                                                                                                                                    |
| P1-C9  | **A domain row carries `is_primary`** (one per site, enforced by a partial unique index) instead of `sites.primary_domain_id`. Changing the primary domain starts the account's apply job (since step 4: redirects to the primary change at the edge; it was panel data only in step 3).                                                                                                                                                                                                                                                                                                                                                                                                                                          | No circular foreign key between `sites` and `domains`. Which name visitors are redirected to is now part of the edge config, so it goes through the same job as every other change.                       |
| P1-C10 | **`www.` is added as its own domain row** (a checkbox, on by default when creating a site). Instead of a site-wide `www_mode`, each domain has **`redirect_to_primary`** (step 4): on for the `www.` row created with a site, off otherwise, never on the primary (`PATCH /domains/{id}`).                                                                                                                                                                                                                                                                                                                                                                                                                                        | Caddy does the redirect (301 to `https://<primary>/`). A per-domain switch covers www→apex, apex→www (make www primary, then redirect the apex) and old domains alike.                                    |
| P1-C11 | **`PATCH /sites/{id}`** changes PHP version and document root together, instead of `/sites/{id}/php`. Added `GET /sites` (list, filterable by account), `GET /sites/options` (PHP versions, server IPs) and `POST /sites/{id}/apply` (retry after an error).                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | One settings form, one job. The list and options feed the Sites screen; retry is needed when an apply fails.                                                                                              |
| P1-C12 | **A site change reuses the account apply job.** Every site or domain change marks the account `provisioning` (409 `account_busy` while another change runs), and the job writes the account's complete vhost list.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | The agent takes the complete desired state (P1-C3), so there is nothing site-specific to send. One change per account at a time removes ordering problems.                                                |
| P1-C13 | **`EnsureAccountRuntime` creates document roots**, not a new RPC. It works as the account uid, one folder at a time, without following symlinks. A starter `index.html` goes only into a folder the agent created. A symlink or file in the way fails with `doc_root_blocked`.                                                                                                                                                                                                                                                                                                                                                                                                                                                    | Creating folders where the vhosts are written keeps the two in step, and the account owns its files from the start.                                                                                       |
| P1-C14 | **Domains are stored in punycode** (IDNA 2008 via `golang.org/x/net/idna`, now a direct dependency) and shown in Unicode. The panel's own host name is reserved.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | One spelling per name for uniqueness checks and for Caddy; people still see the name they typed.                                                                                                          |
| P1-C15 | **The DNS check compares A/AAAA records with `ORBIO_SERVER_IPS`** (comma-separated, up to 16). It runs after each apply for domains not yet checked, and on demand (`POST /domains/{id}/dns-check`). Results: `ok`, `mismatch`, `missing`, `unconfigured` (no server IPs set) and `error`.                                                                                                                                                                                                                                                                                                                                                                                                                                        | Behind NAT the server can't reliably learn its own public address, so the operator states it. The check is advisory: a site is served whatever DNS says.                                                  |
| P1-C16 | Limits: 200 sites per account (or the account's `limits.sites`) and 100 domains per site.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         | Keeps one account's vhost file and container restart within reason until plans arrive.                                                                                                                    |
| P1-C17 | **The agent renders Caddy's whole JSON config** (one `ApplyEdge` RPC with every host on the server, plus the panel route) and loads it with one `POST /load` on Caddy's admin unix socket, instead of adding and removing routes one by one. Caddy runs that file through a systemd drop-in; the hand-written `deploy/caddy/Caddyfile` is gone.                                                                                                                                                                                                                                                                                                                                                                                   | One idempotent call, like `EnsureAccountRuntime` (P1-C3): nothing to get out of step, a restart starts from the last config Caddy accepted, and a refused config changes nothing.                         |
| P1-C18 | **Caddy in development is the pinned release binary** (`bin/caddy`, v2.11.9, SHA-512 checked by `make bin/caddy`) run by `deploy/dev/run.sh` on `127.0.0.1:8443`/`:8480`, not a container (§14.10 said container).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | The agent must reach Caddy's admin unix socket and Caddy must read root-written certificate files with the same layout as production; a container would need both bind-mounted and its own network setup. |
| P1-C19 | **Pebble and `pebble-challtestsrv`** (v2.10.3, pinned by digest) in `compose.dev.yaml`: Pebble is the dev/CI ACME CA (`PEBBLE_VA_ALWAYS_VALID=1`), and challtestsrv is the DNS server the panel's DNS check asks in dev (`ORBIO_DNS_RESOLVER=127.0.0.1:8053`; it answers 127.0.0.1 and ::1 for every name, so `ORBIO_SERVER_IPS=127.0.0.1,::1`).                                                                                                                                                                                                                                                                                                                                                                                  | Certificates are really issued and served end to end in Playwright, and CI never calls Let's Encrypt.                                                                                                     |
| P1-C20 | **Certificate endpoints:** `POST /domains/{id}/certificate` (request or retry ACME; 409 `dns_not_ready` unless the DNS check is `ok` or `unconfigured`), `PUT` (upload certificate and key), `DELETE` (stop using the upload; an automatic one follows if DNS points here). All three go through the account's apply job. Rate limit: 20 per hour per account. Automatic certificates are also requested by every apply for domains whose DNS points here.                                                                                                                                                                                                                                                                        | One path for every edge change (P1-C12); the DNS precheck keeps failed validations from using up the CA's limits.                                                                                         |
| P1-C21 | **Certificate status** (`pending`, `issued`, `failed`, `expiring`, `expired`) comes from **probing the edge over TLS** with SNI (`ORBIO_EDGE_TLS_ADDR`, default `127.0.0.1:443`), not from reading Caddy's storage. The apply job waits up to 45 s for new certificates; a scheduled `system:cert_check` (every 10 min, asynq scheduler, deduplicated) checks the rest. Pending for 15 min is `failed`. `expiring` means less than 14 days left, or less than a quarter of the lifetime for short-lived certificates. Owners get one notification per problem.                                                                                                                                                                    | The probe sees exactly what visitors see, whichever CA issued it, and needs no access to Caddy's files. Short-lived certificates (6-day ones exist, and Pebble's) would otherwise always look expiring.   |
| P1-C22 | **Uploaded keys are sealed with the keyring** using `certificate-key:<domain id>` as associated data, and the upload is parsed and re-encoded (`certs.ParseUpload`) before it is stored.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | Same protection as TOTP secrets (§14.7); a key copied to another domain's row does not decrypt.                                                                                                           |
| P1-C23 | **Account containers trust `X-Forwarded-For`** (`useIpInProxyHeader 1`). This changed the runtime config hash, so each container is recreated once on its next apply.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | Sites see the visitor's address. Safe because the container port is on the host's loopback only and Caddy replaces the header (SECURITY.md).                                                              |
| P1-C24 | **New settings:** `ORBIO_DNS_RESOLVER` (DNS server for the DNS check; system resolver if empty) and `ORBIO_EDGE_TLS_ADDR` for the API and worker; `--edge-dir`, `--caddy-admin-socket`, `--caddy-group`, `--edge-http-addr`, `--edge-https-addr`, `--panel-host`, `--panel-api-upstream`, `--panel-web-upstream`, `--acme-email`, `--acme-ca`, `--acme-ca-root` and `--edge-log-dir` for the agent (empty `--edge-dir` turns the edge off: jobs log it and carry on).                                                                                                                                                                                                                                                             | Dev, CI and production differ only in flags.                                                                                                                                                              |
| P1-C25 | **Issuers:** Let's Encrypt, then ZeroSSL, when `--acme-email` is set (Caddy's own defaults otherwise); only the configured CA when `--acme-ca` is set (Pebble in dev).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | Matches Caddy's recommended setup; one CA being down or rate-limited does not stop issuance.                                                                                                              |
| P1-C26 | `make test-edge-config` (in CI's `test` job) renders a sample edge config and runs `caddy validate` on it with the pinned release.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | The agent's unit tests check the JSON's shape; only Caddy itself can say it will load it.                                                                                                                 |
| P1-C27 | **The agent acts as the account user per thread:** each file call locks an OS thread, sets supplementary groups, `setfsgid` and `setfsuid` to the account (each checked by reading it back), then drops every capability with `capset`. The thread is never unlocked, so Go discards it afterwards. The unit adds only `CAP_SETUID` and `CAP_SETGID` to the bounding set; the syscall filter already allowed these calls.                                                                                                                                                                                                                                                                                                         | P1-D9 asked for the account's uid. The kernel then enforces ownership even if a path check were wrong, and no other goroutine is affected.                                                                |
| P1-C28 | **Path resolution uses Go's `os.Root`** opened on the account's home, after `pathsafe.Clean`'s lexical check, in place of calling `openat2` directly. `logs/`, `tmp/` and `trash/` at the top of the home are managed by the agent and cannot be changed through the file manager.                                                                                                                                                                                                                                                                                                                                                                                                                                                | `os.Root` refuses any path that leaves the folder, symlinks included, and the standard library maintains it.                                                                                              |
| P1-C29 | **Separate endpoints per action** under `/accounts/{id}/files`: list, `content` (read, save), `folders`, `move`, `permissions`, `trash` (move to, list, `{trash_id}/restore`, `delete`), `archive`, `extract`, `uploads` (start, status, chunk, complete, cancel) and `download` (no copy yet), not one `/files/ops` endpoint.                                                                                                                                                                                                                                                                                                                                                                                                    | Each action has its own schema, authz row, rate limit and audit action.                                                                                                                                   |
| P1-C30 | **Extra agent RPCs:** `ListDir`, `ReadFile` (streamed), `WriteFile` (with a version check so a stale editor cannot overwrite newer changes), `UploadChunk`/`FinishUpload`/`AbortUpload`, `MakeDir`, `MovePath`, `ChmodPath`, `TrashPaths`, `ListTrash`, `RestoreTrash`, `DeleteTrash`, `ArchivePaths`, `ExtractArchive`, `PurgeFiles`.                                                                                                                                                                                                                                                                                                                                                                                            | Every action is one typed call the agent validates on its own.                                                                                                                                            |
| P1-C31 | **Uploads** are sessions in Redis (24 h, bound to the user and the account) with chunks of up to 4 MiB sent to `PUT .../files/uploads/{id}?offset=N`; the browser resumes from the size the server reports. The staged file lives in the account's `tmp/orbio-uploads` and counts as the account's own file. Maximum file size: `--max-upload-mb` (2048 by default).                                                                                                                                                                                                                                                                                                                                                              | Large uploads survive a dropped connection, and no request needs a large body.                                                                                                                            |
| P1-C32 | **Body limits at the edge:** 1 MiB for the panel, 8 MiB only for the file save and upload chunk paths (exact path patterns, so nothing gets both).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | Keeps the strict default everywhere else.                                                                                                                                                                 |
| P1-C33 | **Archives:** zip only. At most 50,000 entries and 4 GiB unpacked, and no more than 200 times the archive's size once it passes 1 MiB; every name is checked before anything is written; symlinks and special files are skipped; files get 0644, or 0755 if the owner could execute them; extraction goes into a new folder.                                                                                                                                                                                                                                                                                                                                                                                                      | Zip-slip and zip-bomb defences from P1-D9; skipping links means an archive cannot plant a link to another place.                                                                                          |
| P1-C34 | **Trash** is `trash/<time>-<random>/` in the account's home with the original path beside it; entries older than 7 days and upload leftovers older than 24 h are removed by the account reconcile job.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | Restoring works without the database, and the account owns what it deleted.                                                                                                                               |
| P1-C35 | **The code editor is CodeMirror 6** (P1-D17), loaded with `next/dynamic`: grammars for PHP, HTML, CSS, JS/TS, JSON, Markdown, XML and YAML load on demand by file extension; files up to 5 MiB; Ctrl+S saves; a warning before unsaved changes are lost. Syntax colours reuse design tokens checked by `check-contrast.py`. Tab indents, and Escape inside the editor does not close the sheet, so Esc then Tab moves focus out.                                                                                                                                                                                                                                                                                                  | Works under the strict CSP with the request's nonce; no `unsafe-eval` or `unsafe-inline`.                                                                                                                 |
| P1-C36 | **Step 6 tests added:** every file command run as root through the service (ownership and modes); one account cannot reach another's files by link or by path; two real containers must not reach each other or the host ports (skipped on Docker Desktop, run in CI on Docker Engine); axe scans of the open editor and the site detail page in both themes; the e2e suite run against the production build. E2E helpers find accounts by search, so leftovers cannot hide rows.                                                                                                                                                                                                                                                 | §14.8 asked for "wrong account cannot reach another account's path" and "container cannot reach another container".                                                                                       |
| P1-C37 | **Custom seccomp and AppArmor profiles for account containers are not done.** SECURITY.md had pencilled them in for step 6, but the approved plan (P1-D2) uses Docker's default seccomp profile, and Docker applies its `docker-default` AppArmor profile where the host has AppArmor. They are now listed as later hardening that needs your go-ahead.                                                                                                                                                                                                                                                                                                                                                                           | Writing profiles that do not break PHP, WordPress and OpenLiteSpeed needs its own testing, not a last-minute addition.                                                                                    |
| P1-C38 | **MariaDB 12.3 (LTS) runs socket-only** (`skip-networking`); the agent signs in as root by `unix_socket` (no root password exists). Account containers mount the socket's folder read-only at `/run/mysqld`, PHP's default, so `localhost` works in `wp-config.php`. Dev runs the same version in Docker with the socket bind-mounted to `/srv/orbiopanel-dev/mariadb`.                                                                                                                                                                                                                                                                                                                                                           | No TCP port to attack; nothing secret to store for the agent.                                                                                                                                             |
| P1-C39 | **Database RPCs are `CreateDatabase`, `DropDatabase`, `CreateDbUser`, `ResetDbUserPassword`, `DropDbUser`, `SetDbAccess`, `ListDatabases`, `PurgeDatabases`, `ExportDatabase`, `ImportDatabase`** (§14.4 named `EnsureDatabase`, `SetGrants`, `DatabaseSizes` and streamed export/import). Access is one of none / read only (`SELECT, SHOW VIEW`) / all, per user and database.                                                                                                                                                                                                                                                                                                                                                  | Each call does one thing the panel can retry; access levels instead of raw privilege lists keep the UI and the checks simple.                                                                             |
| P1-C40 | **GRANT names escape `_`** (`shop\_wp`): in GRANT, `_` and `%` are wildcards, so `shop_a_b` would also match `shopxa_b`, another account's database. Users also get `MAX_USER_CONNECTIONS 30`. Limits: `limits.databases` (default and maximum 100) and 100 users per account.                                                                                                                                                                                                                                                                                                                                                                                                                                                    | Found while writing the isolation test; the test fails without the escaping (mutation-tested).                                                                                                            |
| P1-C41 | **Panel rows and MariaDB change together:** each change runs in a transaction that locks the account row, writes the row and calls the agent last, so a refusal stores nothing. A grant change that fails part-way puts back the server-side changes already made. Passwords are returned once and never stored or audited. Deleting an account drops its databases and users after its container is gone.                                                                                                                                                                                                                                                                                                                        | Desired state stays in PostgreSQL (§14.2) without a separate repair job for databases.                                                                                                                    |
| P1-C42 | **Export and import write and read files in the account's home** instead of streaming through the API (§14.4 said "stream"). Export: `mariadb-dump` as root into `backups/databases/<db>-<time>.sql.gz`, written as the account's user, downloaded with the file manager. Import: a `.sql`/`.sql.gz` file from the home (uploaded with the file manager), run by the `mariadb` client as the account's uid with `--sandbox --binary-mode --local-infile=0`, signed in as the hidden, normally locked `<account>__import` user that holds ALL on the target database only; `DEFINER` clauses are removed. Both are background jobs; one per account at a time.                                                                     | Reuses resumable uploads and downloads; the dump counts against the account's disk; customer SQL never runs as root or with client-side file or shell access (mutation-tested).                           |
| P1-C43 | **Dev machine:** `mariadb-client` 10.11 from Ubuntu's `noble-security` pocket was installed in WSL (your go-ahead, 2026-12-09; `archive.ubuntu.com` did not resolve). Production installs the client from MariaDB's repository with the server.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | 10.11's dump and client work against the 12.3 server for everything the tests cover.                                                                                                                      |
| P1-C44 | **WP-CLI 3.0.1 is in the site image** at `/usr/local/lib/orbio/wp-cli.phar`, fetched with `ADD --checksum=sha256:…` (the release's signature checked against the WP-CLI release key 63AF 7AA1 … F226 F0BC06 on 2026-12-09). The agent runs it with `docker exec` in the account's container, as the account's uid, through `timeout(1)`, with the PHP binary of the site's version and `WP_CLI_STRICT_ARGS_MODE=1`; arguments are built from typed fields, and the database and admin passwords go in on stdin (`--prompt`), never as arguments.                                                                                                                                                                                  | WP-CLI gets the same rights as the site's own PHP and nothing more; no shell, no argument from the request reaches WP-CLI unchecked.                                                                      |
| P1-C45 | **Install needs an empty document root** (or only the agent's starter page); a failed install empties it again and drops the database the job made. The install job makes its own database and user (`<account>_wp_<6 hex>`, counted against the account's limits), uses `https://` when the primary domain has a certificate, and refuses `admin`/`administrator` as the admin name. A failed install can be started again.                                                                                                                                                                                                                                                                                                      | Never overwrites a customer's files; a failure leaves nothing half-made.                                                                                                                                  |
| P1-C46 | **The admin password is made by the API, shown once in the install response and sealed with the keyring** (AAD bound to the site) for the queued job; it is never stored, logged or audited.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | The queue (Redis) never holds it in the clear (integration test reads the queued task).                                                                                                                   |
| P1-C47 | **LiteSpeed's page cache is on in every container's server config** with `enableCache 0` (only responses the LiteSpeed Cache plugin marks are cached), each vhost storing its cache in the home at `.lscache/<vhost>`. Purge runs the plugin's purge and removes that folder; turning the cache off also clears it.                                                                                                                                                                                                                                                                                                                                                                                                               | Works with OpenLiteSpeed out of the box; the cache counts against the account's disk and can be cleared without the web server's help.                                                                    |
| P1-C48 | **Every WordPress action is a background job** (install, check, update, cache on/off, purge): the API's 60 s write timeout is too short for wordpress.org downloads. Steps that talk to wordpress.org are retried twice on a network error (cURL 6/7/28/35/52/56). One WordPress call per site at a time (`wp_busy`); `wordpress_user` limit 30 a minute.                                                                                                                                                                                                                                                                                                                                                                         | Same live job view as everything else; brief network trouble does not fail an install.                                                                                                                    |
| P1-C49 | **xterm.js 6.0.0 is patched to carry the CSP nonce** (P1-D20): every `createElement("style")` in its ES module build becomes `Object.assign(…, {nonce: globalThis.__xtermCspNonce})`, which the terminal sets from get-nonce. The patch is generated by `patches/xterm-csp-nonce.py` (it refuses if the number of style elements changes); `xterm-csp.test.ts` fails if any style element lacks the nonce or bundlers would load another build. The terminal e2e test checks the nonces and fails on any CSP violation; it passes against the production build.                                                                                                                                                                   |
| P1-C50 | **Opening a terminal takes a ticket.** `POST /api/v1/accounts/{id}/terminal` checks `terminal.open`, the account (not suspended or being deleted), step-up (5 min), the `terminal_user` limit (10 a minute) and one terminal per user per account (a Redis lock, refreshed while open), and returns a random ticket good once for 30 s. `GET /ws/v1/accounts/{id}/terminal?ticket=…` redeems it only for the same session, user and account and from the panel's origin, then checks permission and account again. (Browsers cannot read the status of a refused WebSocket handshake, hence the two steps.)                                                                                                                       |
| P1-C51 | **The socket protocol:** binary frames are terminal bytes both ways; text frames are JSON (`resize` from the browser; `ready`, `idle_warning`, `exit`, `error`, `closed` with a reason from the server). It closes after 15 min without input (warning a minute before), after 4 h, when the session ends or the account is suspended (re-checked every 30 s), or when the browser stops answering pings.                                                                                                                                                                                                                                                                                                                         |
| P1-C52 | **`OpenShell` is the agent's one client-streaming RPC** (the interceptor allow-lists it; the meta is checked on the first message). It runs `bash` with a TTY by `docker exec` in the account's running container as the account's uid:gid, `HOME=/home/site`, at most 4 at a time per account, 64 KiB per input message, 1000×500 at most, 12 h backstop. When the stream ends, a clean-up exec as the same uid sends SIGHUP to the shell (bash passes it to its jobs) and SIGKILL 2 s later; the agent needs no CAP_KILL. Jobs started with `nohup`/`disown` survive, inside the container's limits.                                                                                                                            |
| P1-C53 | **The site image ships `/usr/local/lib/orbio/shellrc`** (the shell's start-up file): a prompt with the account name (the uid has no passwd entry in the container), `php` and `wp` for the newest PHP, then the user's own `~/.bashrc`. Bash history goes to the account's home like any other file; the panel stores no keystrokes or output.                                                                                                                                                                                                                                                                                                                                                                                    |
| P1-C54 | **`terminal_sessions`** records who opened a terminal in which account, from which IP, when it ended and why (`closed`, `exited`, `idle`, `max_duration`, `session_ended`, `account_unavailable`, `agent_error`, `server_stopped`, `lost`); `terminal.open` and `terminal.close` (with the duration) are audited. Rows a crashed API left open are closed as `lost` at the next open. Three CSP problems found by the new production-build check were fixed too: the client kept switching get-nonce to the nonce of each client-side navigation (the document keeps its first CSP), Radix Select's fixed `<style>` had no nonce (now allowed by its hash, recomputed by a unit test), and Zod probed for `eval` (now `jitless`). |
| P1-C55 | **supercronic 0.2.52 is in the site image** (checksum-pinned to the digest GitHub publishes). It runs as the account's uid next to OpenLiteSpeed, reads `/etc/orbio/cron/crontab` (a new read-only mount of the account's runtime directory) and reloads it by inotify when the agent replaces it, so a cron change never restarts the website. A watchdog loop in the entrypoint restarts supercronic alone 10 s after it stops (it exits on a crontab it cannot read): cron problems never take the site down.                                                                                                                                                                                                                  |
| P1-C56 | **`WriteCrontab` takes typed jobs (id, schedule, command), never crontab text.** Each crontab line is `<schedule> /usr/local/lib/orbio/cron-run <job id>`; the command goes into its own script file `cron/jobs/<id>.sh`, written before the crontab that names it. The agent accepts only digits, `*`, `,`, `-`, `/` and single spaces in five bounded fields, or `@hourly`…`@annually`; commands are one line, no control characters, at most 4096 bytes; at most 100 jobs. Fuzzed.                                                                                                                                                                                                                                             |
| P1-C57 | **The job runner (`cron-run`) runs the script with bash in `/home/site`** with `php` and `wp` (shared `env.sh`, also used by the terminal), stops it after 1 hour (exit 124), and records each run in `~/.orbio/cron/<id>/` as `<start ns>.out` (first 64 KiB of stdout and stderr, plus one byte to detect a cut) and `<start ns>.meta` (`start end status`). It keeps the newest 20. supercronic does not overlap runs of one job.                                                                                                                                                                                                                                                                                              |
| P1-C58 | **The API normalises schedules** (`validate.CronSchedule`): month and weekday names become numbers, `5/15` becomes `5-59/15`, `7` for Sunday is refused, and a schedule that never fires (30 February) is refused as `cron_schedule_never_runs`. It also computes the next run times (when day of month and day of week are both restricted, either matches, as in Vixie cron). Times are UTC. `POST /api/v1/cron/preview` checks a schedule as it is typed.                                                                                                                                                                                                                                                                      |
| P1-C59 | **Cron changes are synchronous, not jobs:** create, change and delete run in a transaction that holds the account's row lock and ends by writing the account's whole crontab (enabled jobs only); if the agent refuses, nothing is stored. Every account apply also rewrites the crontab, so drift heals. `cron.read` / `cron.write`; suspended accounts are read-only; `cron_user` limit 60 a minute; 50 jobs per account. The audit log keeps the schedule and a SHA-256 prefix of the command, not the command (it may hold tokens).                                                                                                                                                                                           |
| P1-C60 | **Run history:** a scheduled task (`system:cron_collect`, every minute) and opening a job's history read new runs into `cron_runs` (newest 20 per job; output stored as text with invalid UTF-8 replaced and NUL removed). A run without a result for 70 minutes is shown as "No result" (the container stopped during it). A job with "notify me" gets an in-panel notification for a new failure, at most one an hour, linking to its history.                                                                                                                                                                                                                                                                                  |
| P1-C61 | **Stats retention is by `DELETE`, not partitions.** `metric_points` is one table keyed by scope, id, resolution (60, 300, 3600 s) and bucket; the hourly task deletes raw points after 7 days, 5-minute points after 30 days and hourly points after 13 months, plus points of deleted accounts and sites. The app role cannot create or drop partitions, and at one row per minute per host, account and site the table stays small.                                                                                                                                                                                                                                                                                             |
| P1-C62 | **Site requests and bandwidth come from Caddy's per-host metrics** (`apps.http.metrics.per_host`, read by the new `EdgeTraffic` RPC from the admin socket), not from JSON access logs. Only requests the `reverse_proxy` handler served count (redirects and error pages do not). Nothing is logged per request, so no visitor IPs or URLs are stored. Counters reset when Caddy restarts; the worker treats a smaller value as a reset.                                                                                                                                                                                                                                                                                          |
| P1-C63 | **Account usage comes from Docker's one-shot stats** (`AccountMetrics`, every running account container, four at a time), not from reading cgroup files: the same numbers, with network counters included. Memory leaves out reclaimable page cache, as `docker stats` does. Account CPU is a percent of one core; host CPU a percent of all.                                                                                                                                                                                                                                                                                                                                                                                     |
| P1-C64 | **The worker turns counters into rates.** The agent returns cumulative counters with their read time; the worker keeps the last read in `metric_counters` and stores a rate only when the previous read is 10 s to 5 min old. Each point goes in the minute the agent read it. Ranges: 1h reads one-minute points, 24h five-minute points, 7d and 30d hourly points; gaps are not filled (the charts break the line).                                                                                                                                                                                                                                                                                                             |
| P1-C65 | **Disk use is a walk of the home as the account's uid** (`DiskUsage`, hourly), kept inside the home by `os.Root`, never following symlinks, counting allocated blocks and each hard-linked file once, stopped at 2 million entries or 3 minutes (then reported as a lower bound). At 90% of `limits.disk_mb` the owner gets an in-panel notice, at most once a day.                                                                                                                                                                                                                                                                                                                                                               |
| P1-C66 | **The worker re-sends the edge config once after it starts**, so an upgraded agent's Caddy config (with the metrics above) is loaded without waiting for an account change. The agent leaves an unchanged config as it is.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |

---

## 15. Phase 2 plan: apps

Scope from the brief: **Node.js, Python, Django, Ruby/Rails, Git deploy, logs, rollback.**

Phase 1 hosts PHP sites, which OpenLiteSpeed runs per request. An app is different: a long-running process the customer's own code starts (`node server.js`, `gunicorn`, `puma`), built from a Git repository. Most of the design below is about running customer builds and processes with the same isolation as PHP sites, and about deploys that can be undone.

### 15.1 Decisions I need from you

Same as §1: reply "approve all", or change any by number.

| #      | Decision                              | Recommendation                                                                                                                                                                                                                                                                                                                                                                                                                   | Alternatives                                                                | Why                                                                                                                                                                                                          |
| ------ | ------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| P2-D1  | **Where an app runs**                 | **One container per app**, from our runtime image for its language, as the account's uid, with the same hardening as the site container (P1-D2: no capabilities, read-only root, `no-new-privileges`, limits) on the **account's own network**. Caddy proxies the app's domains to it on a loopback port, exactly like a site.                                                                                                   | Inside the account's OpenLiteSpeed container (OLS can proxy to app servers) | An app crash, restart or deploy touches only that app; each app can use a different language version; limits apply per app. Reuses the Phase 1 edge, network and container code.                             |
| P2-D2  | **Runtime images**                    | Our own images, **one per language family** (Node.js, Python, Ruby), each with **every version that still gets security fixes on build day** (as P1-D6), built from Dockerfiles in this repo, pinned by digest, scanned by Trivy in CI. The app picks its version.                                                                                                                                                               | Official `node`/`python`/`ruby` images; one image per version               | We control what is inside and can scan it; one image per family keeps the number of images small (as P1-C1 did for PHP).                                                                                     |
| P2-D3  | **Build and release model**           | **Build, then release, never in place.** A deploy clones the commit and runs the build (`npm ci && npm run build`, `pip install` into a venv, `bundle install`) in a **separate, short-lived build container** as the account's uid, into `apps/<app>/releases/<id>/` in the home. An optional **release command** (`python manage.py migrate`, `rails db:migrate`) runs next. Only then does the app switch to the new release. | Build inside the running app container; Heroku/Paketo buildpacks            | A failed build or migration leaves the running release untouched. Builds get network access (package registries) and higher limits than the app, and never run on the host. Buildpacks are large and opaque. |
| P2-D4  | **Zero-downtime switch and rollback** | The new release starts in a **new container** on a new port; when its **health check** passes (HTTP path, default `/`, 60 s), Caddy's route switches to it and the old container stops. The last **5 releases** are kept; **rollback** starts a kept release the same way (no rebuild). A failed health check leaves the old release serving.                                                                                    | Restart in place (a few seconds down)                                       | Deploys and rollbacks become boring: either the new version is healthy and takes over, or nothing changes.                                                                                                   |
| P2-D5  | **Git access**                        | Deploy from a Git URL and branch. Public HTTPS repositories need nothing; private ones use a **per-app deploy key** (Ed25519) the panel generates and shows the public half of, sealed with the keyring at rest. Git runs **in the build container**, never on the host; the first SSH host key seen is pinned per app. Upload of a zip instead of Git is not in Phase 2.                                                        | Personal access tokens; GitHub/GitLab OAuth apps                            | Deploy keys are read-only and scoped to one repository; tokens usually grant much more. OAuth apps need a public callback URL and registration per panel.                                                    |
| P2-D6  | **Push to deploy**                    | A **webhook URL per app** with a secret; the API verifies **GitHub's HMAC signature** (`X-Hub-Signature-256`) or **GitLab's token**, accepts only pushes to the app's branch, rate-limits, and queues a deploy. Manual "Deploy now" and "Deploy this commit" in the panel.                                                                                                                                                       | Polling the repository                                                      | Standard and instant; signature checks mean a leaked URL alone cannot trigger deploys.                                                                                                                       |
| P2-D7  | **Frameworks**                        | **Presets** fill in the build, release and start commands and the health path, all editable: **Node.js** (npm, pnpm or yarn from the lockfile; `npm start`), **Python** (WSGI/ASGI with gunicorn or uvicorn), **Django** (`collectstatic` at build, `migrate` at release), **Ruby/Rack** and **Rails** (`assets:precompile`, `db:migrate`, puma). The app gets `PORT` and listens on it.                                         | Auto-detection only                                                         | Presets cover the brief's frameworks without guessing; every command stays visible and editable.                                                                                                             |
| P2-D8  | **Environment variables and secrets** | Stored in PostgreSQL **sealed with the keyring**, passed to the containers as environment variables, **never shown again after saving** (only names; values can be replaced). Changing them restarts the app (same zero-downtime switch).                                                                                                                                                                                        | Values readable in the panel                                                | The usual place for API keys and database passwords; a stolen panel session should not reveal them.                                                                                                          |
| P2-D9  | **Logs**                              | App stdout/stderr go to Docker's log driver with **size-capped rotation** (10 MB × 5 per app); the panel **streams them live** (WebSocket, as the terminal) and shows the recent lines. **Build and release logs** are the deploy job's log (already streamed and stored). Searching, retention beyond the cap and shipping logs elsewhere are later.                                                                            | Logs as files in the home                                                   | Nothing new to install; the cap bounds disk use; the customer cannot fill the host's disk with logs.                                                                                                         |
| P2-D10 | **Databases for apps**                | Apps use the **Phase 1 MariaDB** (Django and Rails both support it), connecting over its socket mounted into the app and build containers. **Customer PostgreSQL is not in Phase 2.**                                                                                                                                                                                                                                            | Add customer PostgreSQL now                                                 | Many Django and Rails apps prefer PostgreSQL, but a second customer database server is a large addition (backups, users, limits). Tell me if you want it in Phase 2; it would be its own step.               |
| P2-D11 | **Limits**                            | Each app has its own memory, CPU and process limits (defaults from the account's limits); a build gets up to **2 GB, 2 CPUs, 15 minutes**, one build per account at a time. At most **10 apps per account** (or `limits.apps`).                                                                                                                                                                                                  | Builds inside the app's limits                                              | Builds (npm, bundler) need far more memory than the app itself for a short time; one at a time stops a customer from monopolising the server.                                                                |
| P2-D12 | **Delivery: split into 2a and 2b**    | **2a**: runtime images, apps, Git deploy (manual), builds and releases, zero-downtime switch, rollback, env vars, logs — for **Node.js** first. **Stop for review.** **2b**: Python and Django, Ruby and Rails, webhooks, deploy keys for private repositories. **Stop for review.**                                                                                                                                             | One big Phase 2                                                             | 2a builds the whole pipeline end to end with one language; 2b adds the others on top of it.                                                                                                                  |

Still open from earlier phases and **not** blocking Phase 2 work: pushing `phase-1a` so CI runs (P1-D19 isolation test, Semgrep, Trivy), Node.js 26 for the panel itself (§13).

### 15.2 Architecture additions

```
Browser ─HTTPS─► Caddy :443 ─┬─ site domains ─► ols-<account> container (Phase 1)
                             └─ app domains ──► app-<account>-<app>-<release> container (one per app)
                                                 runtime image (node | python | ruby), uid h_<account>,
                                                 apps/<app>/releases/<id> mounted read-only, PORT set

deploy job (worker) ─gRPC─► agent ─► build container (same image + git, network on, higher limits,
                                       writes apps/<app>/releases/<id>/ as the account's uid)
                                   ─► release command container ─► new app container ─► health check
                                   ─► Caddy route switch ─► old container stopped
```

- **An app is a site with a process.** It reuses domains, certificates, DNS checks and the edge from Phase 1: a domain points either to a site or to an app.
- **Every deploy is a job** with a live log (clone, build, release, start, health, switch), as in Phase 1. One deploy per app at a time; a new one queues behind it.
- **Releases are immutable folders** in the home, owned by the account; the app container mounts its release read-only and gets a writable `tmp` and the app's `shared/` folder (uploads, `.env`-style files the customer manages).

### 15.3 Data model additions

```sql
apps         id, account_id, name, runtime (node|python|ruby), runtime_version, preset,
             git_url, git_branch, build_cmd, release_cmd, start_cmd, health_path,
             limits jsonb, current_release_id, status, deploy_key_pub, deploy_key_sealed,
             webhook_secret_sealed, created_at, updated_at
app_env      app_id, name, value_sealed, updated_at              -- values never returned
app_releases id, app_id, number, commit_sha, commit_message, status (building|ready|failed|live|retired),
             job_id, created_at, started_at
domains      + app_id (exactly one of site_id / app_id)
```

### 15.4 Agent contract additions

| Area   | RPCs                                                                                                                                           |
| ------ | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| Builds | `BuildRelease` (stream: clone, build, release command; typed commands run as argv through a fixed shell entry point inside the container only) |
| Apps   | `StartAppRelease` (new container, health check), `StopApp`, `RemoveApp`, `PruneReleases`                                                       |
| Logs   | `AppLogs` (server stream, follow or tail)                                                                                                      |
| Keys   | `GenerateDeployKey` is done in the API (keyring), not the agent                                                                                |

Customer commands (build, release, start) are the customer's own code and run only inside their containers, like cron commands (P1-C56): the agent validates their shape (one line, size, no control characters), never their meaning.

### 15.5 API additions

- `GET/POST /accounts/{id}/apps`, `GET/PATCH/DELETE /apps/{id}`, `GET /apps/presets`
- `POST /apps/{id}/deploy` (`{commit?}`), `GET /apps/{id}/releases`, `POST /apps/{id}/releases/{rid}/rollback`
- `GET/PUT /apps/{id}/env` (names only out; values in), `POST /apps/{id}/restart`
- `GET /ws/v1/apps/{id}/logs` (ticket, as the terminal), `POST /hooks/apps/{id}` (public, signature-checked)
- New authz actions `app.read`, `app.write`, `app.deploy`; rate limits `app_user`, `deploy_user`, `webhook_ip`.

### 15.6 Front end

An **Apps** section (in the sidebar since Phase 0, now live): list with status and current release; create wizard (runtime, preset, Git URL, domain); app page with tabs **Overview** (status, domains, deploy button), **Deploys** (releases, live build log, rollback), **Environment**, **Logs** (live), **Settings**. Same patterns, translations and accessibility checks as Phase 1.

### 15.7 Security additions

- Builds and apps run only in containers, as the account's uid, with the P1-D2 hardening; builds are the only containers with more than the app's limits.
- Webhooks: signature or token required, constant-time compare, body size cap, per-IP and per-app rate limits, replay of the same delivery id ignored.
- Deploy keys and env values sealed at rest, never logged or audited (names only).
- Git URLs: `https://` or `ssh://`/scp-style only; no `file://`, `ext::` or local paths; Git runs with `protocol.allow` restricted inside the build container.
- New STRIDE rows, fuzzing for Git URLs, preset commands, webhook payload parsing and env names.

### 15.8 Delivery order

**Phase 2a**

1. Node.js runtime image (+ CI build and scan); `apps`, `app_releases`, `app_env`; Apps list and create (no deploy yet).
2. `BuildRelease` and `StartAppRelease`: Git clone (public HTTPS), build, start, health check, Caddy route; deploy job with live log.
3. Releases, zero-downtime switch, rollback, pruning; environment variables.
4. Live logs; app stats on the existing charts.
5. Tests completed, SECURITY.md, README and the checklist. **Stop for your review.**

**Phase 2b**

6. Python image, Python and Django presets.
7. Ruby image, Rack and Rails presets.
8. Deploy keys for private repositories; webhooks (GitHub, GitLab).
9. Tests completed, SECURITY.md, README and the checklist. **Stop for your review.**

### 15.9 Commands that will change this machine

- Build the runtime images locally (`make images`), as for the site image.
- Nothing else new: builds and apps use the Docker Engine, MariaDB and Caddy already set up for Phase 1.
