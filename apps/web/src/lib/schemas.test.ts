import { describe, expect, it } from "vitest"

import {
  backupCodeSchema,
  certUploadSchema,
  changePasswordSchema,
  codePointLength,
  domainInput,
  envVarsSchema,
  isValidDocRoot,
  loginSchema,
  passwordStrength,
  profileSchema,
  resetSchema,
  totpSchema,
} from "./schemas"

function firstError(r: { success: boolean; error?: { issues: { message: string }[] } }) {
  return r.success ? undefined : r.error?.issues[0]?.message
}

describe("certUploadSchema", () => {
  const cert = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
  const key = "-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\n"
  it("accepts PEM blocks and trims them", () => {
    const r = certUploadSchema.safeParse({ certificate: `  ${cert}`, private_key: key })
    expect(r.success && r.data.certificate.startsWith("-----BEGIN")).toBe(true)
    for (const k of ["RSA ", "EC "]) {
      const pk = key.replaceAll("PRIVATE KEY", `${k}PRIVATE KEY`)
      expect(certUploadSchema.safeParse({ certificate: cert, private_key: pk }).success).toBe(true)
    }
  })
  it("refuses empty, swapped, encrypted and oversized input", () => {
    expect(firstError(certUploadSchema.safeParse({ certificate: "", private_key: key }))).toBe("required")
    expect(firstError(certUploadSchema.safeParse({ certificate: key, private_key: cert }))).toBe(
      "certificate_pem",
    )
    const enc = key.replaceAll("PRIVATE KEY", "ENCRYPTED PRIVATE KEY")
    expect(firstError(certUploadSchema.safeParse({ certificate: cert, private_key: enc }))).toBe(
      "private_key_pem",
    )
    const big = cert + "A".repeat(33000)
    expect(firstError(certUploadSchema.safeParse({ certificate: big, private_key: key }))).toBe(
      "certificate_pem",
    )
  })
})

describe("domainInput", () => {
  it.each([
    ["example.com", "example.com"],
    ["  shop.example.co.in. ", "shop.example.co.in"],
    ["münchen.de", "münchen.de"],
  ])("accepts %j", (input, want) => {
    const r = domainInput.safeParse(input)
    expect(r.success && r.data).toBe(want)
  })
  it.each([
    "",
    "localhost",
    "http://example.com",
    "example.com:80",
    "*.example.com",
    "a b.com",
    "a..b",
    "-a.com",
    "a@b.com",
  ])("rejects %j", (input) => {
    expect(domainInput.safeParse(input).success).toBe(false)
  })
})

describe("isValidDocRoot", () => {
  it.each(["", "sites/example.com/public", "/public_html/", "a-b/c_d/e.f"])("accepts %j", (v) => {
    expect(isValidDocRoot(v)).toBe(true)
  })
  it.each(["..", "../etc", "a/../b", "a//b", ".git", "a/.env", "logs", "tmp/x", "a b", "ü"])(
    "rejects %j",
    (v) => {
      expect(isValidDocRoot(v)).toBe(false)
    },
  )
})

describe("loginSchema", () => {
  it("accepts a normal login and trims the email", () => {
    const r = loginSchema.safeParse({ email: "  alice@example.com ", password: "x" })
    expect(r.success && r.data.email).toBe("alice@example.com")
  })
  it.each([
    [{ email: "", password: "x" }, "required"],
    [{ email: "not-an-email", password: "x" }, "email"],
    [{ email: "a@b.co", password: "" }, "required"],
    [{ email: "a@b.co", password: "x".repeat(513) }, "password_max"],
  ])("rejects %j with %s", (input, code) => {
    expect(firstError(loginSchema.safeParse(input))).toBe(code)
  })
})

describe("new password rules", () => {
  it("counts code points like the API (Go utf8.RuneCountInString)", () => {
    expect(codePointLength("abc")).toBe(3)
    expect(codePointLength("प्रिया")).toBe(6) // combining marks are separate runes
    expect(codePointLength("🔐🔐")).toBe(2) // astral characters count once
  })
  it("requires 12 to 128 characters", () => {
    expect(firstError(resetSchema.safeParse({ password: "short", confirm: "short" }))).toBe("password_min")
    expect(firstError(resetSchema.safeParse({ password: "🔐".repeat(129), confirm: "🔐".repeat(129) }))).toBe(
      "password_max",
    )
    expect(resetSchema.safeParse({ password: "a".repeat(12), confirm: "a".repeat(12) }).success).toBe(true)
  })
  it("requires the confirmation to match", () => {
    const r = changePasswordSchema.safeParse({
      current: "old",
      password: "correct horse battery",
      confirm: "correct horse batterx",
    })
    expect(r.success).toBe(false)
    expect(r.error?.issues[0]?.path).toEqual(["confirm"])
    expect(r.error?.issues[0]?.message).toBe("password_mismatch")
  })
})

describe("totpSchema", () => {
  it.each(["123456", "000000"])("accepts %s", (code) => {
    expect(totpSchema.safeParse({ code }).success).toBe(true)
  })
  it.each(["12345", "1234567", "12345a", " 123456", "１２３４５６"])("rejects %j", (code) => {
    expect(totpSchema.safeParse({ code }).success).toBe(false)
  })
})

describe("backupCodeSchema", () => {
  it.each([
    ["K7QD-M2XP", "K7QDM2XP"],
    ["k7qd m2xp", "K7QDM2XP"],
    ["K7QDM2XP", "K7QDM2XP"],
  ])("normalises %j", (input, want) => {
    const r = backupCodeSchema.safeParse({ code: input })
    expect(r.success && r.data.code).toBe(want)
  })
  it.each(["K7QD-M2X", "K7QD-M2XP0", "O0I1-AAAA", "K7QD_M2XP", ""])("rejects %j", (code) => {
    expect(firstError(backupCodeSchema.safeParse({ code }))).toBe("backup_code")
  })
})

describe("profileSchema", () => {
  it("rejects unknown locales and themes", () => {
    expect(profileSchema.safeParse({ name: "A", locale: "fr", theme: "light" }).success).toBe(false)
    expect(profileSchema.safeParse({ name: "A", locale: "hi", theme: "neon" }).success).toBe(false)
    expect(profileSchema.safeParse({ name: "   ", locale: "en", theme: "dark" }).success).toBe(false)
  })
})

describe("passwordStrength", () => {
  it("rates length first, then variety", () => {
    expect(passwordStrength("")).toBe(0)
    expect(passwordStrength("Ab1!")).toBe(1)
    expect(passwordStrength("abcdefghijkl")).toBe(2)
    expect(passwordStrength("Abcdefghij1k")).toBe(3)
    expect(passwordStrength("correct horse battery staple")).toBe(4)
  })
})

describe("envVarsSchema", () => {
  const one = (name: string, value = "x", saved = false) =>
    envVarsSchema.safeParse({ vars: [{ name, value, saved }] })
  it("takes ordinary names and keeps values as given", () => {
    for (const n of ["DATABASE_URL", "_x", "node_env", "A1"]) expect(one(n).success).toBe(true)
    const r = envVarsSchema.parse({ vars: [{ name: "  KEY ", value: " a\nb ", saved: false }] })
    expect(r.vars[0]).toEqual({ name: "KEY", value: " a\nb ", saved: false })
  })
  it("refuses bad and reserved names, NUL and long values", () => {
    for (const n of ["", "1A", "A-B", "A B", "A=B", "x".repeat(129)]) expect(one(n).success).toBe(false)
    for (const n of ["PORT", "home", "Path", "ORBIO_CMD", "orbio_x"]) {
      expect(one(n).error?.issues[0]?.message).toBe("env_reserved")
    }
    expect(one("A", "a\u0000b").success).toBe(false)
    expect(one("A", "x".repeat(8193)).success).toBe(false)
  })
  it("refuses a name used twice", () => {
    const r = envVarsSchema.safeParse({
      vars: [
        { name: "A", value: "1", saved: true },
        { name: "A", value: "2", saved: false },
      ],
    })
    expect(r.error?.issues[0]?.path).toEqual(["vars", 1, "name"])
    expect(r.error?.issues[0]?.message).toBe("env_duplicate")
  })
})
