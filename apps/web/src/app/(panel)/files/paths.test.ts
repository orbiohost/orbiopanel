import { describe, expect, it } from "vitest"

import {
  archiveName,
  baseName,
  cleanDir,
  crumbs,
  extractName,
  formatMode,
  joinPath,
  modeString,
  nameProblem,
  parentPath,
  parseMode,
} from "./paths"

describe("file manager paths", () => {
  it("joins, splits and builds breadcrumbs", () => {
    expect(joinPath("", "a")).toBe("a")
    expect(joinPath("a/b", "c")).toBe("a/b/c")
    expect(parentPath("a/b/c")).toBe("a/b")
    expect(parentPath("a")).toBe("")
    expect(baseName("a/b/c.txt")).toBe("c.txt")
    expect(crumbs("")).toEqual([])
    expect(crumbs("a/b")).toEqual([
      { name: "a", path: "a" },
      { name: "b", path: "a/b" },
    ])
  })

  it("never lets a URL folder climb out of the home", () => {
    expect(cleanDir("/public_html//x/")).toBe("public_html/x")
    expect(cleanDir("a/./b")).toBe("a/b")
    expect(cleanDir("a/../../etc")).toBe("")
    expect(cleanDir(null)).toBe("")
  })

  it("checks new names", () => {
    expect(nameProblem("index.php")).toBeNull()
    expect(nameProblem("  ")).toBe("empty")
    expect(nameProblem("a/b")).toBe("slash")
    expect(nameProblem("a\\b")).toBe("slash")
    expect(nameProblem("..")).toBe("dots")
    expect(nameProblem("x".repeat(256))).toBe("too_long")
    expect(nameProblem("é".repeat(128))).toBe("too_long") // 256 bytes
    expect(nameProblem("a\u0007")).toBe("control")
  })

  it("reads and writes permission bits", () => {
    expect(formatMode(0o644)).toBe("644")
    expect(formatMode(0o7)).toBe("007")
    expect(parseMode("755")).toBe(0o755)
    expect(parseMode("0644")).toBe(0o644)
    expect(parseMode("4755")).toBeNull()
    expect(parseMode("89")).toBeNull()
    expect(modeString(0o754)).toBe("rwxr-xr--")
  })

  it("suggests archive and folder names that do not exist yet", () => {
    expect(archiveName(["site"], new Set())).toBe("site.zip")
    expect(archiveName(["a.txt"], new Set(["a.zip"]))).toBe("a-2.zip")
    expect(archiveName(["a", "b"], new Set())).toBe("archive.zip")
    expect(extractName("backup.ZIP", new Set(["backup"]))).toBe("backup-2")
  })
})
