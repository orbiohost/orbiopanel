import AxeBuilder from "@axe-core/playwright"
import { test as base, type Page } from "@playwright/test"

import { expect, signIn, test } from "./support/fixtures"

// WCAG 2.2 AA, including colour contrast, in both themes.
const TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]

async function scan(page: Page, label: string) {
  const result = await new AxeBuilder({ page }).withTags(TAGS).analyze()
  const summary = result.violations.flatMap((v) =>
    v.nodes.map(
      (n) =>
        `${v.id}: ${n.target.join(" ")}\n    ${n.html.slice(0, 300)}\n    ${(n.failureSummary ?? v.help).replace(/\s+/g, " ")}`,
    ),
  )
  expect(summary, `${label}\n${summary.join("\n")}`).toEqual([])
}

async function setTheme(page: Page, theme: "light" | "dark") {
  await page.evaluate((t) => localStorage.setItem("theme", t), theme)
  await page.reload()
  await expect(page.locator("html")).toHaveClass(new RegExp(`\\b${theme}\\b`))
}

for (const theme of ["light", "dark"] as const) {
  // Public pages need only the web server: `pnpm test:e2e --grep @public`.
  base(`@public auth pages are accessible (${theme})`, async ({ page }) => {
    for (const path of ["/login", "/forgot-password", "/reset-password"]) {
      await page.goto(path)
      await setTheme(page, theme)
      await scan(page, `${path} (${theme})`)
    }
  })

  test(`panel pages are accessible (${theme})`, async ({ page, user }) => {
    await signIn(page, user)
    await expect(page).toHaveURL(/\/dashboard$/)
    // Panel pages follow the theme saved in the profile, so choose it in the menu.
    await page.getByTestId("theme-toggle").click()
    await page.getByRole("menuitemradio", { name: theme === "dark" ? "Dark" : "Light" }).click()
    const themeClass = new RegExp(`\\b${theme}\\b`)
    await expect(page.locator("html")).toHaveClass(themeClass)
    for (const path of [
      "/dashboard",
      "/settings/account",
      "/settings/security",
      "/settings/sessions",
      "/settings/login-history",
      "/settings/hosting-accounts",
      "/sites",
      "/files",
    ]) {
      await page.goto(path)
      await expect(page.locator("html")).toHaveClass(themeClass)
      await page.waitForLoadState("networkidle")
      await scan(page, `${path} (${theme})`)
    }
  })
}

base("@public pages load with no CSP violations or console errors", async ({ page }) => {
  const problems: string[] = []
  page.on("console", (m) => {
    if (m.type() === "error") problems.push(m.text())
  })
  page.on("pageerror", (e) => problems.push(e.message))
  const res = await page.goto("/login")
  const csp = res?.headers()["content-security-policy"] ?? ""
  expect(csp).toMatch(/script-src 'self' 'nonce-[A-Za-z0-9+/=]+' 'strict-dynamic'/)
  expect(csp).toContain("frame-ancestors 'none'")
  await page.getByRole("button", { name: "Change theme" }).click()
  await page.keyboard.press("Escape")
  expect(problems).toEqual([])
})
