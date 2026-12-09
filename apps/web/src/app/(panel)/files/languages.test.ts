import { describe, expect, it } from "vitest"

import { languageOf, loadLanguage } from "./languages"

describe("languageOf", () => {
  it("picks the language from the extension, ignoring case", () => {
    expect(languageOf("index.php")).toBe("php")
    expect(languageOf("INDEX.PHP")).toBe("php")
    expect(languageOf("site.min.css")).toBe("css")
    expect(languageOf("app.tsx")).toBe("typescript")
    expect(languageOf("config.yml")).toBe("yaml")
    expect(languageOf("logo.svg")).toBe("xml")
  })

  it("treats unknown names, dotfiles and names without an extension as plain text", () => {
    expect(languageOf("README")).toBeNull()
    expect(languageOf(".htaccess")).toBeNull()
    expect(languageOf("archive.tar.gz")).toBeNull()
    expect(languageOf("trailing.")).toBeNull()
  })
})

describe("loadLanguage", () => {
  it("loads every grammar it names", async () => {
    for (const lang of [
      "php",
      "html",
      "css",
      "javascript",
      "typescript",
      "json",
      "markdown",
      "xml",
      "yaml",
    ] as const) {
      await expect(loadLanguage(lang)).resolves.toBeTruthy()
    }
  })
})
