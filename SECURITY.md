# Orbiopanel security

This document is the threat model and the security rules for Orbiopanel. It covers
**Phase 0 (foundation)** as built, and lists what later phases must add. Update it
in every phase: a feature is not done until its threats are here.

- [Reporting a vulnerability](#reporting-a-vulnerability)
- [What we protect](#what-we-protect)
- [Architecture and trust boundaries](#architecture-and-trust-boundaries)
- [Threat model (STRIDE)](#threat-model-stride)
- [Rules for contributors](#rules-for-contributors)
- [How the controls are verified](#how-the-controls-are-verified)
- [Known gaps and later phases](#known-gaps-and-later-phases)
- [Security checklist (run at the end of every phase)](#security-checklist-run-at-the-end-of-every-phase)

## Reporting a vulnerability

A private reporting address and a disclosure policy will be published before the
first public release (Phase 6). Until then, report issues privately to the
maintainers. Please do not open a public issue.

## What we protect

| Asset                   | Why it matters                                                                                            |
| ----------------------- | --------------------------------------------------------------------------------------------------------- |
| Root on the host        | The agent runs as root. Anyone who can make it run arbitrary commands owns every customer on the server.  |
| Customer data and sites | Later phases: files, databases, mail. A tenant must never reach another tenant's data.                    |
| Accounts and sessions   | A stolen admin session is equivalent to root through the panel.                                           |
| Secrets                 | TOTP seeds, the master key, database and SMTP passwords; later, customer database passwords and API keys. |
| The audit log           | The record of who did what. It must be complete and tamper-evident.                                       |

## Architecture and trust boundaries

```
Internet ─▶ [B1] Caddy :443 (TLS, 1 MB body cap, strips Server headers)
               ├─ /api/*, /ws/* ─▶ orbiopanel-api     user orbio-api, 127.0.0.1:8081
               └─ everything else ▶ orbiopanel-web     user orbio-web, 127.0.0.1:3000
                                     (no secrets; forwards only the session cookie to the API)
orbiopanel-api / worker ─▶ [B2] PostgreSQL (role orbio_app: DML only, audit_log INSERT/SELECT)
                        ─▶ [B2] Redis (password, loopback)
                        ─▶ [B3] /run/orbiopanel/agent.sock ─▶ orbiopanel-agent (root)
                                gRPC; SO_PEERCRED uid must be orbio-api
```

| Boundary                 | Who is on the far side         | What we assume                                                                                                                         |
| ------------------------ | ------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| **B1** Internet → panel  | Anyone                         | Fully hostile: forged headers, replayed requests, automated guessing.                                                                  |
| **B2** API → data stores | Postgres and Redis on loopback | Trusted to store data, but the app role cannot change the schema or rewrite audit rows.                                                |
| **B3** API → agent       | The agent, as root             | The API can be compromised. The agent trusts **no** input: every command is typed and allow-listed, every argument is validated again. |
| Web → API                | The Next.js server             | Holds no secrets and makes no decisions. Every check happens in the API.                                                               |

The panel runs as **one origin** (`ORBIO_PUBLIC_URL`). Cookies can therefore be
`SameSite=Strict`, and the API sends no CORS headers at all.

## Threat model (STRIDE)

Each row names the threat, the control as built, and where it lives.

### Spoofing

| Threat                                                 | Control                                                                                                                                                                                                                                                                                                                                                                               | Where                                                                   |
| ------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| Password guessing and credential stuffing              | Argon2id (64 MiB, t=3, p=2), at most 4 hashes at once. Minimum 12 characters; must not contain the email; checked offline against about 1 M breached passwords (SecLists). Rate limits: 5/min per account, 20/min per IP. After 5 failures the account locks with exponential backoff (1, 2, 4… minutes, capped at 60). Unknown emails get the same answer and the same hashing time. | `apps/api/internal/auth/password.go`, `ratelimit/`, `queries/users.sql` |
| Second-factor bypass                                   | After the password, the session is `mfa_pending` and can do nothing else. TOTP (±1 step) with replay protection (the last used step is stored). 10 single-use backup codes, HMAC-hashed. 5 MFA tries per pending session in 10 minutes.                                                                                                                                               | `auth/totp.go`, `auth/backupcodes.go`, `httpapi/auth_handlers.go`       |
| Phishing                                               | Passkeys (WebAuthn), bound to the panel origin, usable as a password replacement or a second factor. Sign-count regressions are audited as a possible cloned key.                                                                                                                                                                                                                     | `httpapi/passkey_handlers.go`                                           |
| Session theft                                          | 256-bit random token; only its SHA-256 is stored. Cookie `__Host-orbio_session; Secure; HttpOnly; SameSite=Strict; Path=/`. A new token at login, at MFA completion and on password change. Idle timeout 30 min, absolute 12 h. Users can see and revoke sessions; a password change revokes the others.                                                                              | `auth/session.go`, `httpapi/me_handlers.go`                             |
| A stolen but unlocked session changing sign-in methods | Step-up re-authentication (5-minute window) before TOTP setup or removal, new backup codes, adding or removing a passkey, and setting a first password.                                                                                                                                                                                                                               | `httpapi/auth_handlers.go` (`reauth`)                                   |
| A process impersonating the API to the agent           | The agent reads `SO_PEERCRED` on every connection and rejects any uid but `orbio-api`'s. The socket directory is `0750 root:orbio-agent`, the socket `0660`.                                                                                                                                                                                                                          | `apps/agent/internal/server/peercred_linux.go`, `listen_linux.go`       |

### Tampering

| Threat                              | Control                                                                                                                                                                                                                                                                                                                                     | Where                                                         |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------- |
| CSRF                                | `SameSite=Strict`; a synchronizer token bound to the session (`X-CSRF-Token`, rotated at login and logout); `Origin` (or `Sec-Fetch-Site`) must match on every unsafe method and on the WebSocket upgrade.                                                                                                                                  | `auth/csrf.go`, `httpapi/server.go`                           |
| SQL injection                       | All SQL is generated by sqlc with parameters. A Semgrep rule fails CI on SQL built from strings.                                                                                                                                                                                                                                            | `db/queries/`, `.semgrep.yml`                                 |
| Malformed or oversized input        | Huma validates every body against its JSON Schema; unknown fields and unknown query parameters are rejected; bodies are capped at 64 KiB (1 MB at Caddy). Validators for email and domain are fuzz-tested.                                                                                                                                  | `httpapi/server.go`, `validate/`                              |
| Command injection through the agent | No shell anywhere. Phase 0 starts no processes at all (system info reads `/proc` and `uname`). Later commands go through `execsafe` only: fixed absolute binary paths, argument arrays, scrubbed environment, timeouts. Enforced by depguard (`os/exec` banned outside `execsafe`) and Semgrep (no `sh -c`, no command built from strings). | `.golangci.yml`, `.semgrep.yml`                               |
| Path traversal and symlink escapes  | `pathsafe` cleans the path, then opens it with `openat2(RESOLVE_BENEATH \| RESOLVE_NO_MAGICLINKS)` relative to the allowed root, so the kernel refuses any `..`, absolute path or symlink that would leave the root. Fuzz-tested.                                                                                                           | `apps/agent/internal/pathsafe/`                               |
| Rewriting history                   | `audit_log` is append-only: the app role has INSERT and SELECT only, and a trigger rejects UPDATE, DELETE and TRUNCATE. Each row carries a SHA-256 hash chained to the previous row; `orbiopanel-api audit verify` checks the whole chain.                                                                                                  | `migrations/00001_init.sql`, `audit/`                         |
| Open redirects after login          | `?next=` must be a same-origin path. It is normalised and then checked again (this second check caught `/..//evil`). Tested with 20,000 random inputs.                                                                                                                                                                                      | `apps/web/src/lib/security.ts`                                |
| Forged client IP                    | The devproxy and Caddy replace `X-Forwarded-For`; the web server forwards only the rightmost entry.                                                                                                                                                                                                                                         | `cmd/devproxy`, `deploy/caddy/Caddyfile`, `lib/api/server.ts` |

### Repudiation

| Threat             | Control                                                                                                                                                                                                                                                                                                            |
| ------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| "I didn't do that" | Every security-relevant action and every denial is written to the audit log with actor, IP, request ID and outcome. Users see their own activity and sign-in history (method, result, IP, device).                                                                                                                 |
| Lost audit records | `audit.Write` uses its own transaction and ignores client disconnects. A failed write is logged as `audit.write.failed`. Records of denials, and records written after the action has already happened (for example a successful sign-in), do not fail the request; monitoring must alert on `audit.write.failed`. |

### Information disclosure

| Threat                              | Control                                                                                                                                                                                                                                                                                                                                                                                              | Where                                                           |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------- |
| Account enumeration                 | Sign-in, password reset and passkey flows answer the same way for unknown accounts.                                                                                                                                                                                                                                                                                                                  | `httpapi/auth_handlers.go`                                      |
| Secrets at rest                     | TOTP seeds are sealed with AES-256-GCM using keys derived from the master key, which is stored outside the database in a root-only file and handed to the API and worker through systemd `LoadCredential`. Every ciphertext records its key version, for rotation.                                                                                                                                   | `internal/crypto/`                                              |
| Secrets in logs or URLs             | A slog handler redacts password, token, secret, cookie and authorization fields. The reset token travels in the URL fragment (never sent to servers or Referer) and is posted in the body. Semgrep rules ban logging secret-named fields, secrets in query strings, and credentials in web storage.                                                                                                  | `audit/redact.go`, `.semgrep.yml`                               |
| XSS                                 | Nonce-based CSP built per request: `script-src 'self' 'nonce-…' 'strict-dynamic'`, `object-src 'none'`, `base-uri 'none'`, `frame-ancestors 'none'`. Inline styles are allowed only by nonce or by two exact hashes (Sonner's stylesheet and the empty stylesheet). React escapes output; Semgrep bans `dangerouslySetInnerHTML`, `innerHTML` and `eval`. The API answers with `default-src 'none'`. | `apps/web/src/proxy.ts`, `lib/security.ts`, `httpapi/server.go` |
| Clickjacking and cross-origin leaks | `frame-ancestors 'none'`, `X-Frame-Options: DENY`, COOP and CORP `same-origin`, `Referrer-Policy: strict-origin-when-cross-origin`, a restrictive `Permissions-Policy`, HSTS (2 years).                                                                                                                                                                                                              | `next.config.ts`, `httpapi/server.go`                           |
| Caching of private pages            | `Cache-Control: no-store` on the API, `private, no-store` on panel pages.                                                                                                                                                                                                                                                                                                                            |                                                                 |
| Tenants reading each other's data   | Every query that touches user data is scoped to the session's user in SQL; another user's session ID returns 404. System endpoints are admin-only (403). Tested end to end.                                                                                                                                                                                                                          | `authz/`, `integration_test.go`                                 |

### Denial of service

| Threat                | Control                                                                                                                |
| --------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| Hash flooding         | At most 4 Argon2id hashes run at once (`ORBIO_ARGON_MAX_CONCURRENT`), and sign-in is rate-limited first.               |
| Expensive endpoints   | Diagnostics and similar jobs: 10 per minute per user.                                                                  |
| Slow or huge requests | Body caps (64 KiB in the API, 1 MB at Caddy), server timeouts, WebSocket read limit 1 KiB and maximum lifetime 1 hour. |

### Elevation of privilege

| Threat                                  | Control                                                                                                                                                                                                                                                                                                                                                                                                    |
| --------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Web or API compromise becoming root     | Only the agent runs as root, and it exposes typed gRPC methods only (unknown methods are rejected). The agent validates every request again and runs with systemd hardening (`NoNewPrivileges`, `ProtectSystem=strict`, `PrivateNetwork`, no capabilities in Phase 0). Web and API run as their own unprivileged users with an empty capability set, `SystemCallFilter=@system-service` and `ProtectHome`. |
| A regular user reaching admin functions | Roles are checked server-side for every operation in one policy table (`authz`), unit-tested for every role × action pair.                                                                                                                                                                                                                                                                                 |
| A compromised dependency                | Lockfiles (`pnpm-lock.yaml`, `go.sum`) with frozen installs; GitHub Actions pinned to commit SHAs; govulncheck, pnpm audit, Trivy, gosec and Semgrep in CI.                                                                                                                                                                                                                                                |

## Rules for contributors

1. **Never run a shell, and never build a command line from strings.** Starting a process happens only in `apps/agent/internal/execsafe`, with a fixed absolute binary path and an argument array.
2. **Every new agent command** is a typed message in `packages/proto`, validates every field on the agent side, gets integration tests (allowed caller, wrong uid, bad input), and goes into this document.
3. **Every request** is authenticated, authorised on the server for the resource's owner, and schema-validated. Never trust IDs from the client.
4. **SQL only through sqlc.** No string building.
5. **Paths from users** go through `pathsafe`. Never `filepath.Join` and hope.
6. **Secrets** are encrypted with the keyring, never logged, never put in URLs, never stored in browser storage.
7. **Every state change** writes an audit entry.
8. **New dependencies** are pinned exactly, at the latest stable version, and noted in PLAN.md.

## How the controls are verified

| Check                                                                                                                                                                | Command                            | Status at the end of Phase 0                                           |
| -------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------- | ---------------------------------------------------------------------- |
| Go unit tests (validators, password policy, TOTP, CSRF, keyring, redaction, authz table, path parameters bound)                                                      | `make test-go`                     | Pass (Windows). Linux-only agent tests run in CI.                      |
| Go fuzz tests (9 targets: paths, parsers, email, domain, redactor, CSRF, backup codes, ciphertext)                                                                   | `make fuzz`                        | All 9 run                                                              |
| Go integration tests against real Postgres and Redis (session rotation, TOTP replay, backup codes, lockout, cross-user access, append-only audit, cookie attributes) | `make test-go-integration`         | Written; first run in CI (needs Docker on Linux)                       |
| Web unit tests (open-redirect guard, CSP builder and hashes, schemas, client CSRF retry, translations)                                                               | `make test-web`                    | 109 pass                                                               |
| Playwright end to end (sign-in, lockout, TOTP, backup codes, passkey, password reset, sessions, theme, Hindi, diagnostics stream)                                    | `make e2e`                         | Written; first full run in CI                                          |
| Accessibility (axe, WCAG 2.2 AA, both themes) and no CSP violations                                                                                                  | `make e2e`                         | Public pages pass; signed-in pages in CI                               |
| Colour contrast of every token pair                                                                                                                                  | `deploy/scripts/check-contrast.py` | Pass (lowest pair 4.74:1)                                              |
| golangci-lint with gosec, depguard and forbidigo                                                                                                                     | `make lint`                        | 0 issues (Linux and Windows)                                           |
| Semgrep project rules, plus a self-test that every rule still fires                                                                                                  | `make security`                    | 0 findings; all 12 rules fire                                          |
| govulncheck                                                                                                                                                          | `make security`                    | Runs in CI. Offline check against OSV: no advisories in code we build. |
| pnpm audit                                                                                                                                                           | `make security`                    | No known vulnerabilities                                               |
| Trivy (dependencies, secrets, misconfiguration)                                                                                                                      | `make security`                    | Runs in CI                                                             |

## Known gaps and later phases

These are **not** done yet. They are listed so nobody assumes otherwise.

| Gap                                                                                                                                                                 | Planned in                                      |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------- |
| Per-customer Linux user and container, resource limits, seccomp and AppArmor profiles, read-only root filesystem, separate networks, no Docker socket in containers | Phase 1 (first customer workloads)              |
| `execsafe` package (Phase 0 starts no processes)                                                                                                                    | Phase 1                                         |
| Host firewall (22, 80, 443, mail, panel port), optional admin IP allow-list, SSH key-only                                                                           | Phase 3 (security centre); installer in Phase 6 |
| API keys and their rate limits                                                                                                                                      | Phase 5                                         |
| Agent over mTLS with pinned certificates (multi-server)                                                                                                             | Phase 5                                         |
| Signed releases, update channel, installer                                                                                                                          | Phase 6                                         |
| External penetration test                                                                                                                                           | Phase 6                                         |
| Container image scanning (Trivy)                                                                                                                                    | Phase 1                                         |
| A private vulnerability-reporting address                                                                                                                           | Before the first public release                 |

## Security checklist (run at the end of every phase)

- [ ] `make check` passes: lint, unit tests, govulncheck, pnpm audit, Semgrep and its self-test, Trivy, generated code up to date.
- [ ] `make test-go-integration` and `make e2e` pass, including the axe scans in both themes.
- [ ] Every new endpoint: authentication, server-side ownership check, schema with `additionalProperties: false`, rate limit if expensive, audit entry. Check with `TestPathParamsDeclared` and the OpenAPI diff.
- [ ] Every new agent command: typed, validated on the agent, no shell, integration-tested, listed here.
- [ ] No secret in logs, URLs, the repo (Trivy secret scan) or browser storage.
- [ ] Response headers on a real page: CSP with nonce, HSTS, nosniff, frame-ancestors none, Referrer-Policy, Permissions-Policy (the e2e header test).
- [ ] New dependencies: pinned, latest stable, licence recorded in THIRD_PARTY_NOTICES.md.
- [ ] This document updated: new assets, boundaries, threats and gaps.
