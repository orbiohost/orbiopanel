import https from "node:https"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 2a step 2: a real deploy. The real agent clones a public repository
// (Heroku's Node.js sample, an Express app that listens on $PORT) in a build
// container, runs npm ci, starts the release in its own container and the
// dev Caddy routes the domain to it (HTTPS on 127.0.0.1:8443 by SNI, with a
// certificate from the dev Pebble CA, which is not trusted here).
const REPO = "https://github.com/heroku/node-js-getting-started.git"
const EDGE_HTTPS = 8443

function fetchEdgeOnce(host: string): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = https.get(
      {
        host: "127.0.0.1",
        port: EDGE_HTTPS,
        path: "/",
        headers: { Host: host },
        servername: host,
        rejectUnauthorized: false,
        timeout: 10_000,
        agent: false,
      },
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

async function fetchEdge(host: string, check: (a: { status: number; body: string }) => boolean) {
  const until = Date.now() + 120_000
  for (;;) {
    const a = await fetchEdgeOnce(host).catch((e: unknown) => ({ status: 0, body: String(e) }))
    if (check(a)) return a
    if (Date.now() > until) throw new Error(`${host}: ${a.status} ${a.body.slice(0, 200)}`)
    await new Promise((r) => setTimeout(r, 1_000))
  }
}

test("an app is deployed from Git and served on its domain", async ({ page, user }) => {
  test.setTimeout(900_000)
  const account = `e2ed${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}-app.example.test`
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

  // The picker shows only once the accounts have loaded (and only when
  // there is more than one), so wait for the list first.
  const picker = page.getByRole("combobox", { name: "Hosting account" })
  const newApp = page.getByTestId("new-app")
  const chooseAccount = async () => {
    await page.goto("/apps")
    await expect(newApp).toBeEnabled()
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(picker.or(newApp).first()).toBeVisible()
  }
  await chooseAccount()
  await expect(page.getByText("No apps yet")).toBeVisible()
  await newApp.click()
  const sheet = page.getByRole("dialog", { name: "New app" })
  await sheet.getByLabel("Name", { exact: true }).fill("hello")
  await sheet.getByLabel("Repository URL").fill(REPO)
  await sheet.getByRole("button", { name: "Add app" }).click()
  await expect(page.getByText("App added")).toBeVisible()
  await page.getByRole("link", { name: "hello", exact: true }).click()
  await expect(page.getByRole("heading", { name: "hello", level: 1 })).toBeVisible()
  await expect(page.getByText("Not deployed yet.")).toBeVisible()

  // A domain first: it answers 503 until the first deploy.
  await page.getByTestId("add-app-domain").click()
  const add = page.getByRole("dialog", { name: "Add domain" })
  await add.getByLabel("Domain", { exact: true }).fill(domain)
  await add.getByRole("button", { name: "Add domain" }).click()
  await expect(page.getByText("Done")).toBeVisible({ timeout: 60_000 })
  await expect(page.getByRole("row").filter({ hasText: domain })).toBeVisible()
  await fetchEdge(domain, (a) => a.status === 503)

  await page.getByTestId("deploy").click()
  await expect(page.getByText("Deploying…").first()).toBeVisible()
  // The live build log streams in.
  await expect(page.getByText(/\[git\] Cloning https:\/\/github\.com\/heroku/)).toBeVisible({
    timeout: 120_000,
  })
  await expect(page.getByText(/is live: release 1/)).toBeVisible({ timeout: 600_000 })
  await expect(page.getByText(/^Live: release 1, [0-9a-f]{7} /)).toBeVisible()
  const release = page.getByRole("row").filter({ hasText: "#1" })
  await expect(release).toContainText("Live")

  const served = await fetchEdge(domain, (a) => a.status === 200)
  expect(served.body).toContain("Getting Started")

  // The Deploy button fades back in once the deploy has finished; check
  // contrast only after the transition.
  const deployButton = page.getByTestId("deploy")
  await expect(deployButton).toBeEnabled()
  await expect.poll(() => deployButton.evaluate((el) => getComputedStyle(el).opacity)).toBe("1")
  // The mouse still rests on the button it clicked; check the resting colours.
  await page.mouse.move(0, 0)
  await axe(page, "app detail (light)")
  await setPanelTheme(page, "dark")
  await axe(page, "app detail (dark)")
  await setPanelTheme(page, "light")

  // Deleting the app takes its domain off the edge.
  await chooseAccount()
  const row = page.getByRole("row").filter({ hasText: "hello" })
  await row.getByRole("button", { name: "Actions for hello" }).click()
  await page.getByRole("menuitem", { name: "Delete" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill("hello")
  await confirm.getByRole("button", { name: "Delete" }).click()
  await expect(page.getByText("App deleted")).toBeVisible()
  await fetchEdge(domain, (a) => a.status !== 200 && a.status !== 503)

  expect(await page.evaluate(() => (window as unknown as { cspViolations: string[] }).cspViolations)).toEqual(
    [],
  )
  await deleteAccount(page, account, user.password)
})
