import { createHash } from "node:crypto"
import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import { join } from "node:path"

import { describe, expect, it } from "vitest"

import {
  buildCsp,
  EMPTY_STYLE_HASH,
  isPublicPath,
  RADIX_SELECT_STYLE_HASH,
  safeNextPath,
  SONNER_STYLE_HASH,
} from "./security"

describe("safeNextPath", () => {
  it.each([
    ["/settings/security", "/settings/security"],
    ["/sites?tab=ssl", "/sites?tab=ssl"],
    ["/dashboard", "/dashboard"],
    // Percent-encoded CR/LF stays encoded: it is just text in a path.
    ["/%0d%0aSet-Cookie:x", "/%0d%0aSet-Cookie:x"],
  ])("keeps same-origin path %s", (input, want) => {
    expect(safeNextPath(input)).toBe(want)
  })

  it.each([
    null,
    undefined,
    "",
    "https://evil.example/",
    "//evil.example/x",
    "/\\evil.example",
    "\\\\evil.example",
    "javascript:alert(1)",
    "/foo\nbar",
    "/foo\u0000",
    "dashboard",
    "/login", // never loop back to a public page
    "/login/2fa?x=1",
    "/..//evil.example", // normalises to //evil.example
    "/a/../..//evil.example",
    "/dashboard/../login",
    "/" + "a".repeat(600),
  ])("rejects %j", (input) => {
    expect(safeNextPath(input)).toBe("/dashboard")
  })

  it("never produces a value that leaves the origin", () => {
    for (const s of ["/./\\evil", "/..//evil", "/\t/evil", "/@evil.example"]) {
      const out = safeNextPath(s)
      expect(out.startsWith("/")).toBe(true)
      expect(out.startsWith("//")).toBe(false)
      expect(new URL(out, "https://panel.example").origin).toBe("https://panel.example")
    }
  })
})

describe("safeNextPath (randomised)", () => {
  // Deterministic PRNG so a failure is reproducible.
  let seed = 0x9e3779b9
  const rand = () => {
    seed ^= seed << 13
    seed ^= seed >>> 17
    seed ^= seed << 5
    return (seed >>> 0) / 0x100000000
  }
  const pieces = [
    "/",
    "//",
    "\\",
    ".",
    "..",
    "%2f",
    "%5c",
    "@",
    ":",
    "?",
    "#",
    "\t",
    "\n",
    "evil.example",
    "http:",
    "a",
    "login",
    "%2e%2e",
    " ",
  ]

  it("never leaves the origin for 20 000 hostile inputs", () => {
    for (let i = 0; i < 20_000; i++) {
      let s = rand() < 0.8 ? "/" : ""
      const n = 1 + Math.floor(rand() * 8)
      for (let j = 0; j < n; j++) s += pieces[Math.floor(rand() * pieces.length)] ?? ""
      const out = safeNextPath(s)
      const u = new URL(out, "https://panel.example")
      if (
        u.origin !== "https://panel.example" ||
        out.startsWith("//") ||
        !out.startsWith("/") ||
        isPublicPath(u.pathname)
      ) {
        throw new Error(`escaped: ${JSON.stringify(s)} -> ${JSON.stringify(out)}`)
      }
    }
  })
})

describe("isPublicPath", () => {
  it("lists only the auth pages", () => {
    expect(isPublicPath("/login")).toBe(true)
    expect(isPublicPath("/reset-password")).toBe(true)
    expect(isPublicPath("/dashboard")).toBe(false)
    expect(isPublicPath("/login/../dashboard")).toBe(false)
  })
})

describe("buildCsp", () => {
  const prod = buildCsp("abc123", false)
  const dev = buildCsp("abc123", true)

  it("requires the nonce for scripts and has no unsafe-inline or unsafe-eval in production", () => {
    expect(prod).toContain("script-src 'self' 'nonce-abc123' 'strict-dynamic'")
    expect(prod).not.toContain("unsafe-eval")
    expect(prod).toContain(
      `style-src-elem 'self' 'nonce-abc123' ${SONNER_STYLE_HASH} ${RADIX_SELECT_STYLE_HASH} ${EMPTY_STYLE_HASH}`,
    )
    expect(prod.match(/'unsafe-inline'/g)).toHaveLength(1) // style attributes only
    expect(prod).toContain("style-src-attr 'unsafe-inline'")
  })

  it("blocks framing, plugins, base and foreign form targets", () => {
    for (const d of [
      "frame-ancestors 'none'",
      "object-src 'none'",
      "base-uri 'none'",
      "form-action 'self'",
      "frame-src 'none'",
    ]) {
      expect(prod).toContain(d)
    }
    expect(prod).toContain("upgrade-insecure-requests")
  })

  it("only relaxes what dev tooling needs", () => {
    expect(dev).toContain("'unsafe-eval'")
    expect(dev).not.toContain("upgrade-insecure-requests")
    expect(dev).toContain("frame-ancestors 'none'")
  })
})

describe("SONNER_STYLE_HASH", () => {
  it("matches the CSS the installed sonner injects", () => {
    const entry = createRequire(import.meta.url).resolve("sonner")
    const src = readFileSync(entry.replace(/index\.js$/, "index.mjs"), "utf8")
    const marker = '__insertCSS("'
    const start = src.indexOf(marker, src.indexOf("function __insertCSS") + 1) + marker.length - 1
    let end = start + 1
    while (src[end] !== '"') end += src[end] === "\\" ? 2 : 1
    const css = JSON.parse(src.slice(start, end + 1)) as string
    expect(css.startsWith("[data-sonner-toaster]")).toBe(true)
    const hash = `'sha256-${createHash("sha256").update(css, "utf8").digest("base64")}'`
    expect(hash).toBe(SONNER_STYLE_HASH)
  })

  it("EMPTY_STYLE_HASH is the hash of the empty string and nothing else", () => {
    expect(EMPTY_STYLE_HASH).toBe(`'sha256-${createHash("sha256").update("", "utf8").digest("base64")}'`)
  })
})

describe("RADIX_SELECT_STYLE_HASH", () => {
  it("matches the CSS the installed Radix Select renders", () => {
    // Resolve it the way the UI package does (radix-ui → @radix-ui/react-select).
    // Vitest runs in apps/web.
    const fromUi = createRequire(join(process.cwd(), "../../packages/ui/package.json"))
    const fromRadix = createRequire(fromUi.resolve("radix-ui"))
    const entry = fromRadix.resolve("@radix-ui/react-select")
    const src = readFileSync(entry.replace(/index\.js$/, "index.mjs"), "utf8")
    const css = /__html: `(\[data-radix-select-viewport\][^`]*)`/.exec(src)?.[1] ?? ""
    expect(css).not.toBe("")
    const hash = `'sha256-${createHash("sha256").update(css, "utf8").digest("base64")}'`
    expect(hash).toBe(RADIX_SELECT_STYLE_HASH)
  })
})
