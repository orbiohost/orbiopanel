import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import { dirname, join } from "node:path"

import { describe, expect, it } from "vitest"

// patches/@xterm__xterm@6.0.0.patch puts the CSP nonce on every <style>
// element xterm.js creates (see patches/README.md). Without it, the strict
// production CSP blocks them and the terminal renders broken, which the dev
// server (whose CSP allows inline styles) would not show.
describe("xterm.js under the strict CSP", () => {
  const require = createRequire(import.meta.url)
  const dir = dirname(require.resolve("@xterm/xterm/package.json"))
  const pkg = JSON.parse(readFileSync(join(dir, "package.json"), "utf8")) as { module?: string }

  it("bundlers load the patched ES module build", () => {
    expect(pkg.module).toBe("lib/xterm.mjs")
  })

  it("every style element gets the nonce", () => {
    const src = readFileSync(join(dir, "lib/xterm.mjs"), "utf8")
    const all = src.match(/createElement\("style"\)/g) ?? []
    const nonced =
      src.match(
        /Object\.assign\([\w$.]+\.createElement\("style"\),\{nonce:globalThis\.__xtermCspNonce\|\|""\}\)/g,
      ) ?? []
    expect(all.length).toBeGreaterThan(0)
    expect(nonced.length).toBe(all.length)
  })
})
