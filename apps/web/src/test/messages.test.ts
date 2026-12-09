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

describe("translations", () => {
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
    ]
    const missing = codes.filter((c) => !enFlat.has(`errors.${c}`))
    expect(missing).toEqual([])
  })
})
