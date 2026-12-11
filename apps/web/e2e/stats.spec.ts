import type { Locator } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Runs against the real agent and worker: points appear as the worker
// collects them, once a minute.

// The chart's code loads after the card's heading, so give it a moment
// before deciding that there are no points yet.
async function drawn(chart: Locator): Promise<number> {
  await chart.waitFor({ timeout: 8_000 }).catch(() => undefined)
  return chart.count()
}

test("the dashboard charts the server's and an account's usage", async ({ page, user }) => {
  test.setTimeout(300_000)
  const account = `e2es${Date.now().toString(36)}`.slice(0, 16)
  await page.addInitScript(() => {
    const w = window as unknown as { cspViolations: string[] }
    w.cspViolations = []
    document.addEventListener("securitypolicyviolation", (e) =>
      w.cspViolations.push(`${e.effectiveDirective} ${e.blockedURI} ${e.sample}`),
    )
  })

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    // Server usage: memory is stored from the first read; wait for it.
    const host = page.locator("[data-slot=card]").filter({ hasText: "Server usage" })
    await expect
      .poll(
        async () => {
          await page.goto("/dashboard")
          await host.getByRole("button", { name: "1 hour" }).click()
          await expect(host.getByRole("button", { name: "1 hour" })).toHaveAttribute("aria-pressed", "true")
          await expect(host.getByRole("heading", { name: "Memory" })).toBeVisible()
          return drawn(host.getByRole("img", { name: /^Memory over the last 1 hour/ }))
        },
        { timeout: 180_000, intervals: [10_000] },
      )
      .toBe(1)
    await expect(host.locator(".recharts-area-curve").first()).toBeVisible()
    await expect(host.getByText("Disk space for hosting accounts")).toBeVisible()

    // The table view shows the same points as text.
    await host.getByRole("button", { name: "Show as table" }).click()
    const memTable = host.getByRole("table", { name: "Memory" })
    await expect(memTable.getByRole("row").nth(1)).toContainText(/[KMG]iB/)
    await host.getByRole("button", { name: "Show as chart" }).click()

    // Account usage for the new account (its container is running).
    const usage = page.locator("[data-slot=card]").filter({ hasText: "Account usage" })
    await page.goto(`/dashboard?account=${await accountId(page, account)}`)
    await expect(usage.getByText(account, { exact: true })).toBeVisible()
    await usage.getByRole("button", { name: "1 hour" }).click()
    await expect
      .poll(
        async () => {
          await page.reload()
          await usage.getByRole("button", { name: "1 hour" }).click()
          await expect(usage.getByRole("heading", { name: "Disk activity" })).toBeVisible()
          return drawn(usage.getByRole("img", { name: /^Memory over the last 1 hour/ }))
        },
        { timeout: 150_000, intervals: [10_000] },
      )
      .toBe(1)
    await expect(usage.getByText("100% is one CPU core in full use.")).toBeVisible()

    await axe(page, "dashboard stats (light)")
    await setPanelTheme(page, "dark")
    await expect(usage.getByRole("img", { name: /^Memory over the last 1 hour/ })).toBeVisible()
    await axe(page, "dashboard stats (dark)")
    await setPanelTheme(page, "light")

    expect(
      await page.evaluate(() => (window as unknown as { cspViolations: string[] }).cspViolations),
    ).toEqual([])
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})

async function accountId(page: import("@playwright/test").Page, name: string): Promise<string> {
  const res = await page.request.get("/api/v1/accounts")
  const body = (await res.json()) as { items: { id: string; name: string }[] }
  const a = body.items.find((x) => x.name === name)
  if (!a) throw new Error(`no account ${name}`)
  return a.id
}
