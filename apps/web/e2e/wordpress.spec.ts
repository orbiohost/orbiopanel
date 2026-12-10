import { execFileSync } from "node:child_process"
import http from "node:http"

import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Runs against the real agent, Docker and MariaDB, and downloads WordPress
// and LiteSpeed Cache from wordpress.org: it needs internet. Set
// ORBIO_E2E_OFFLINE=1 to skip it.

type Answer = { status: number; body: string; cache: string }

/** GET / from the account's container, with the site's Host header. */
function fetchSite(account: string, host: string): Promise<Answer> {
  const out = execFileSync("docker", ["port", `orbio-${account}`, "8080/tcp"], { encoding: "utf8" })
  const port = Number(/127\.0\.0\.1:(\d+)/.exec(out)?.[1])
  if (!port) throw new Error(`no published port for orbio-${account}: ${out}`)
  return new Promise((resolve, reject) => {
    const req = http.get(
      { host: "127.0.0.1", port, path: "/", headers: { Host: host }, timeout: 20_000 },
      (res) => {
        let body = ""
        res.on("data", (c: Buffer) => (body += c.toString()))
        res.on("end", () =>
          resolve({
            status: res.statusCode ?? 0,
            body,
            cache: String(res.headers["x-litespeed-cache"] ?? "").toLowerCase(),
          }),
        )
      },
    )
    req.on("error", reject)
    req.on("timeout", () => req.destroy(new Error("timeout")))
  })
}

/** Starts a job with action and waits for it to succeed in the open job dialog. */
async function untilJobDone(page: Page, path: RegExp, action: () => Promise<void>, timeout = 120_000) {
  const answered = page.waitForResponse(
    (r) => r.request().method() === "POST" && path.test(new URL(r.url()).pathname),
  )
  await action()
  const res = await answered
  expect(res.status()).toBe(202)
  const { job } = (await res.json()) as { job: { id: string } }
  await expect(page.locator(`[data-testid="job-status"][data-job-id="${job.id}"]`)).toHaveAttribute(
    "data-status",
    "succeeded",
    { timeout },
  )
}

/** Closes the job dialog with its footer button (the corner X is also "Close"). */
async function closeDialog(page: Page) {
  const dialog = page.getByRole("dialog")
  await dialog.getByRole("button", { name: "Close" }).first().click()
  await expect(dialog).toHaveCount(0)
}

test("WordPress installs with LiteSpeed Cache and its toolkit works", async ({ page, user }) => {
  test.skip(process.env.ORBIO_E2E_OFFLINE === "1", "needs wordpress.org")
  test.setTimeout(600_000)
  const account = `e2ew${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}.example.com`

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    // A PHP site (the default).
    await page.goto("/sites")
    await page.getByTestId("new-site").click()
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await page.getByLabel("Domain").fill(domain)
    await page.getByRole("button", { name: "Add site" }).last().click()
    await expect(page).toHaveURL(/\/sites\/[0-9a-f-]{36}\?job=/)
    await expect(page.getByText("Active", { exact: true })).toBeVisible({ timeout: 60_000 })
    const siteId = /\/sites\/([0-9a-f-]{36})/.exec(page.url())?.[1] ?? ""

    await page.goto(`/wordpress?site=${siteId}`)
    await expect(page.getByRole("heading", { name: "WordPress", level: 1 })).toBeVisible()
    await expect(page.getByRole("heading", { name: "Install WordPress" })).toBeVisible()
    await axe(page, "wordpress install (light)")

    // The form refuses a guessable admin name before sending.
    await page.getByTestId("wp-install").click()
    const sheet = page.getByRole("dialog", { name: "Install WordPress" })
    await sheet.getByLabel("Site title").fill("Orbio E2E Blog")
    await sheet.getByLabel("Admin username").fill("admin")
    await sheet.getByRole("button", { name: "Install WordPress" }).click()
    await expect(sheet.getByText('Choose a less obvious name than "admin".')).toBeVisible()
    await sheet.getByLabel("Admin username").fill("editor")

    // Install: the password shows once, next to the live job.
    await untilJobDone(
      page,
      /\/api\/v1\/sites\/[^/]+\/wordpress$/,
      () => sheet.getByRole("button", { name: "Install WordPress" }).click(),
      300_000,
    )
    const dialog = page.getByRole("dialog", { name: "Installing WordPress" })
    await expect(dialog.getByTestId("wp-password")).toHaveText(/^[A-Za-z0-9]{24}$/)
    await expect(dialog.getByRole("log", { name: "Job log" })).toContainText("LiteSpeed Cache is on")
    await axe(page, "wordpress install job")
    await closeDialog(page)

    await expect(page.getByTestId("wp-version")).toHaveText(/^\d+\.\d+/)
    await expect(page.getByTestId("wp-lscache")).toBeChecked()
    await expect(page.getByRole("table", { name: "Plugins" })).toContainText("litespeed-cache")
    await setPanelTheme(page, "dark")
    await axe(page, "wordpress toolkit (dark)")
    await setPanelTheme(page, "light")

    // The site answers with WordPress; the second request is a cache hit.
    const first = await fetchSite(account, domain)
    expect(first.status).toBe(200)
    expect(first.body).toContain("Orbio E2E Blog")
    expect((await fetchSite(account, domain)).cache).toBe("hit")

    // Purge: the next request is not a hit.
    await untilJobDone(page, /\/wordpress\/purge$/, () => page.getByTestId("wp-purge").click())
    await closeDialog(page)
    expect((await fetchSite(account, domain)).cache).not.toBe("hit")

    // Cache off, then on again.
    await untilJobDone(page, /\/wordpress\/lscache$/, () => page.getByTestId("wp-lscache").click())
    await closeDialog(page)
    await expect(page.getByTestId("wp-lscache")).not.toBeChecked()
    await fetchSite(account, domain)
    expect((await fetchSite(account, domain)).cache).not.toBe("hit")
    await untilJobDone(page, /\/wordpress\/lscache$/, () => page.getByTestId("wp-lscache").click())
    await closeDialog(page)
    await expect(page.getByTestId("wp-lscache")).toBeChecked()

    // Check for updates.
    await untilJobDone(page, /\/wordpress\/scan$/, () => page.getByTestId("wp-scan").click())
    await closeDialog(page)

    // The install's database is listed with the account's databases.
    await page.goto("/databases")
    await expect(page.getByRole("table", { name: "Databases" })).toBeVisible()
    const accounts = page.getByRole("combobox", { name: "Hosting account" })
    if (await accounts.isVisible()) {
      await accounts.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(page.getByRole("table", { name: "Databases" })).toContainText(`${account}_wp_`)
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
