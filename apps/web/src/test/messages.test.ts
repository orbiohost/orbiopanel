import { describe, expect, it } from "vitest"

import en from "../../messages/en.json"
import hi from "../../messages/hi.json"

type Tree = { [k: string]: string | Tree }

function flatten(t: Tree, prefix = ""): Map<string, string> {
  const out = new Map<string, string>()
  for (const [k, v] of Object.entries(t)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (typeof v === "string") out.set(key, v)
    else for (const [kk, vv] of flatten(v, key)) out.set(kk, vv)
  }
  return out
}

// Top-level ICU argument names: {name}, {count, plural, ...}. Tags like <code>.
function args(msg: string): string[] {
  const names = new Set<string>()
  let depth = 0
  for (let i = 0; i < msg.length; i++) {
    const c = msg[i]
    if (c === "{") {
      if (depth === 0) {
        const m = /^\{\s*([A-Za-z_][A-Za-z0-9_]*)/.exec(msg.slice(i))
        if (m?.[1]) names.add(m[1])
      }
      depth++
    } else if (c === "}") depth--
  }
  for (const m of msg.matchAll(/<([a-z]+)>/g)) if (m[1]) names.add(`<${m[1]}>`)
  return [...names].sort()
}

const enFlat = flatten(en)
const hiFlat = flatten(hi)

// next-intl refuses keys with dots (it uses them for nesting).
function dottedKeys(t: Tree, prefix = ""): string[] {
  return Object.entries(t).flatMap(([k, v]) => [
    ...(k.includes(".") ? [`${prefix}${k}`] : []),
    ...(typeof v === "string" ? [] : dottedKeys(v, `${prefix}${k}.`)),
  ])
}

describe("translations", () => {
  it("has no keys with dots", () => {
    expect([...dottedKeys(en), ...dottedKeys(hi)]).toEqual([])
  })

  it("Hindi has exactly the English keys", () => {
    expect([...hiFlat.keys()].sort()).toEqual([...enFlat.keys()].sort())
  })

  it("every message uses the same placeholders in both languages", () => {
    const mismatched: string[] = []
    for (const [key, enMsg] of enFlat) {
      const hiMsg = hiFlat.get(key) ?? ""
      if (JSON.stringify(args(enMsg)) !== JSON.stringify(args(hiMsg))) mismatched.push(key)
    }
    expect(mismatched).toEqual([])
  })

  it("has no empty Hindi strings where English has text", () => {
    const empty = [...enFlat]
      .filter(([k, v]) => v !== "" && (hiFlat.get(k) ?? "").trim() === "")
      .map(([k]) => k)
    expect(empty).toEqual([])
  })

  it("translates every error code the API can return", () => {
    // Codes from apps/api (apiErr / writeProblem) and validation errors.
    const codes = [
      "unauthorized",
      "forbidden",
      "not_found",
      "csrf_failed",
      "origin_forbidden",
      "rate_limited",
      "invalid_credentials",
      "invalid_code",
      "invalid_current_password",
      "reauth_required",
      "reauth_method_required",
      "no_password",
      "password_too_short",
      "password_too_long",
      "password_common",
      "password_contains_email",
      "invalid_email",
      "invalid_name",
      "invalid_label",
      "invalid_token",
      "invalid_credential",
      "ceremony_expired",
      "totp_already_enabled",
      "totp_setup_not_started",
      "mfa_not_enabled",
      "last_sign_in_method",
      "no_passkeys",
      "too_many_passkeys",
      "passkey_exists",
      "agent_unavailable",
      "unavailable",
      "not_ready",
      "internal_error",
      "invalid_cursor",
      // File manager (apps/api file_handlers.go and the agent's codes).
      "invalid_path",
      "path_not_found",
      "path_exists",
      "not_a_directory",
      "not_a_file",
      "path_is_symlink",
      "permission_denied",
      "reserved_path",
      "managed_folder_blocked",
      "file_too_large",
      "file_changed",
      "disk_full",
      "invalid_upload",
      "upload_not_found",
      "upload_offset_mismatch",
      "upload_too_large",
      "upload_incomplete",
      "trash_not_found",
      "too_many_entries",
      "invalid_mode",
      "archive_invalid",
      "archive_too_large",
      "archive_unsafe",
      "archive_mixed_folders",
      "file_not_text",
      "invalid_version",
      "account_deleting",
      "account_suspended",
      "account_missing",
      "agent_error",
      "invalid_offset",
      "chunk_too_large",
      "empty_chunk",
      "body_unreadable",
      // Databases (apps/api database_handlers.go and the agent's codes).
      "invalid_db_name",
      "invalid_db_access",
      "db_exists",
      "db_not_found",
      "db_user_exists",
      "db_user_not_found",
      "databases_unavailable",
      "db_limit_reached",
      "db_user_limit_reached",
      "duplicate_db_user",
      "invalid_dump_path",
      "db_export_failed",
      "db_busy",
      // WordPress (apps/api wordpress_handlers.go and the agent's codes).
      "invalid_wp_request",
      "wp_busy",
      "wp_runtime_not_running",
      "wp_docroot_missing",
      "wp_docroot_not_empty",
      "wp_not_installed",
      "wp_bad_output",
      "wp_already_installed",
      "wp_needs_php",
      "wp_needs_domain",
      "wp_admin_user_guessable",
      "site_not_active",
      // Terminal (apps/api terminal_handlers.go and the agent's codes).
      "terminal_already_open",
      "terminal_ticket_invalid",
      "invalid_terminal_size",
      "shell_busy",
      "runtime_not_running",
      "invalid_shell_request",
      // Cron (apps/api cron_handlers.go and the agent's codes).
      "invalid_cron_schedule",
      "cron_schedule_never_runs",
      "invalid_cron_command",
      "cron_limit_reached",
      "invalid_cron_request",
      "invalid_app_name",
      "invalid_app_preset",
      "invalid_git_url",
      "invalid_git_branch",
      "invalid_app_command",
      "invalid_health_path",
      "app_name_taken",
      "app_limit_reached",
      "apps_unavailable",
      "runtime_version_unavailable",
      "app_busy",
      "invalid_commit",
      "invalid_env",
      "env_value_required",
      "release_not_available",
    ]
    const missing = codes.filter((c) => !enFlat.has(`errors.${c}`))
    expect(missing).toEqual([])
  })
})
