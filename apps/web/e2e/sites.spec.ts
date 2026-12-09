import { execFileSync } from "node:child_process"
import http from "node:http"

import type { Page } from "@playwright/test"

import { expect, signIn, test } from "./support/fixtures"

// Runs against the real root agent and Docker: the site is served by the
// account's OpenLiteSpeed container, which the test asks directly (Caddy
// routing from the internet comes in Phase 1a step 4).

/**
 * GET / from the account's container with the given Host header. A job ends
 * when the container is running; the web server inside may need a few more
 * seconds before it answers, so connection errors are retried.
 */
async function fetchFromContainer(account: string, host: string): Promise<{ status: number; body: string }> {
  const until = Date.now() + 30_000
  for (;;) {
    try {
      return await fetchOnce(account, host)
    } catch (err) {
      if (Date.now() > until) throw err
      await new Promise((r) => setTimeout(r, 500))
    }
  }
}

function fetchOnce(account: string, host: string): Promise<{ status: number; body: string }> {
  const out = execFileSync("docker", ["port", `orbio-${account}`, "8080/tcp"], { encoding: "utf8" })
  const port = Number(/127\.0\.0\.1:(\d+)/.exec(out)?.[1])
  if (!port) throw new Error(`no published port for orbio-${account}: ${out}`)
  return new Promise((resolve, reject) => {
    const req = http.get(
      { host: "127.0.0.1", port, path: "/", headers: { Host: host }, timeout: 10_000 },
      (res) => {
        let body = ""
        res.on("data", (c: Buffer) => (body += c.toString()))
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body }))
      },
    )
    req.on("error", reject)
    req.on("timeout", () => req.destroy(new Error("timeout")))
  })
}

/**
 * Runs action, takes the job id from the API answer it causes and waits until
 * that job has succeeded in the page's live job view.
 */
async function untilJobDone(page: Page, method: string, path: RegExp, action: () => Promise<void>) {
  const answered = page.waitForResponse(
    (r) => r.request().method() === method && path.test(new URL(r.url()).pathname),
  )
  await action()
  const res = await answered
  expect(res.status()).toBe(202)
  const { job } = (await res.json()) as { job: { id: string } }
  await expect(page.locator(`[data-testid="job-status"][data-job-id="${job.id}"]`)).toHaveAttribute(
    "data-status",
    "succeeded",
    { timeout: 90_000 },
  )
}

async function createAccount(page: Page, name: string) {
  await page.goto("/settings/hosting-accounts")
  await page.getByTestId("new-account").click()
  await page.getByLabel("Account name").fill(name)
  await page.getByRole("button", { name: "Create account" }).click()
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await expect(row.getByText("Active", { exact: true })).toBeVisible({ timeout: 60_000 })
}

async function deleteAccount(page: Page, name: string, password: string) {
  await page.goto("/settings/hosting-accounts")
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await row.getByRole("button", { name: `Actions for ${name}` }).click()
  await page.getByRole("menuitem", { name: "Delete" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(name)
  await confirm.getByRole("button", { name: "Delete" }).click()
  const reauth = page.getByRole("dialog", { name: "Confirm it's you" })
  if (
    await reauth.waitFor({ state: "visible", timeout: 3_000 }).then(
      () => true,
      () => false,
    )
  ) {
    await reauth.getByLabel("Password", { exact: true }).fill(password)
    await reauth.getByRole("button", { name: "Confirm" }).click()
  }
  await expect(row).toHaveCount(0, { timeout: 60_000 })
}

test("a site is created, served, changed and deleted", async ({ page, user }) => {
  test.setTimeout(240_000)
  const account = `e2es${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}.example.com`

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  // Sites works now: no "Soon" badge next to it.
  await expect(page.getByRole("link", { name: "Sites", exact: true })).toBeVisible()
  await createAccount(page, account)

  // Create the site (www. is on by default). The form sends the user to the
  // new site's page, which shows the job.
  await page.goto("/sites")
  await page.getByTestId("new-site").click()
  // The account picker only appears when the user has more than one account
  // (for example one left behind by an earlier, interrupted run).
  const picker = page.getByRole("combobox", { name: "Hosting account" })
  if (await picker.isVisible()) {
    await picker.click()
    await page.getByRole("option", { name: account, exact: true }).click()
  }
  await page.getByLabel("Domain").fill(domain)
  await expect(page.getByLabel(`Also serve www.${domain}`)).toBeChecked()
  await untilJobDone(page, "POST", /\/api\/v1\/accounts\/[^/]+\/sites$/, () =>
    page.getByRole("button", { name: "Add site" }).last().click(),
  )
  await expect(page).toHaveURL(/\/sites\/[0-9a-f-]{36}\?job=/)
  await expect(page.getByRole("heading", { name: domain, level: 1 })).toBeVisible()
  const log = page.getByRole("log", { name: "Job log" })
  await expect(log).toContainText("1 site(s)")
  await expect(page.getByText("Active", { exact: true })).toBeVisible({ timeout: 30_000 })
  const domains = page.getByRole("table", { name: "Domains" })
  await expect(domains).toContainText(`www.${domain}`)

  // The account's web server answers for both names with the starter page.
  for (const host of [domain, `www.${domain}`]) {
    const res = await fetchFromContainer(account, host)
    expect(res.status).toBe(200)
    expect(res.body).toContain("This site is ready")
  }

  // Add a domain.
  await page.getByTestId("add-domain").click()
  const addSheet = page.getByRole("dialog", { name: "Add a domain" })
  await addSheet.getByRole("textbox", { name: "Domain" }).fill(`shop.${domain}`)
  await untilJobDone(page, "POST", /\/api\/v1\/sites\/[^/]+\/domains$/, () =>
    addSheet.getByRole("button", { name: "Add domain" }).click(),
  )
  await expect(domains).toContainText(`shop.${domain}`)
  expect((await fetchFromContainer(account, `shop.${domain}`)).body).toContain("This site is ready")

  // Switch to a static site.
  await page.getByLabel("PHP version").click()
  await page.getByRole("option", { name: "Static files only (no PHP)" }).click()
  await untilJobDone(page, "PATCH", /\/api\/v1\/sites\/[^/]+$/, () =>
    page.getByRole("button", { name: "Save changes" }).click(),
  )
  await expect(page.getByText("Static", { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText("Active", { exact: true })).toBeVisible({ timeout: 30_000 })

  // Delete: type the domain; back to the list, which no longer has it.
  await page.getByRole("button", { name: "Delete site" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(domain)
  await confirm.getByRole("button", { name: "Delete site" }).click()
  await expect(page).toHaveURL(/\/sites$/, { timeout: 60_000 })
  await expect(page.getByRole("link", { name: domain })).toHaveCount(0)

  await deleteAccount(page, account, user.password)
})

test("site forms check domains and folders before sending", async ({ page, user }) => {
  test.setTimeout(120_000)
  const account = `e2ev${Date.now().toString(36)}`.slice(0, 16)
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  await page.goto("/sites")
  await page.getByTestId("new-site").click()
  await page.getByLabel("Domain").fill("http://example.com/x")
  await page.getByLabel("Document root").fill("../etc")
  await page.getByRole("button", { name: "Add site" }).last().click()
  await expect(page.getByText("Enter a domain such as example.com, without http:// or a path.")).toBeVisible()
  await expect(page.getByText(/^Use folder names made of letters/)).toBeVisible()
  await page.getByRole("button", { name: "Cancel" }).click()
  await deleteAccount(page, account, user.password)
})
