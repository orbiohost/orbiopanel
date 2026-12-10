import { execFileSync } from "node:child_process"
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

// The app's running containers (the dev agent and this test share Docker).
function appContainers(appId: string): string[] {
  return execFileSync("docker", [
    "ps",
    "--filter",
    `label=org.orbiopanel.app=${appId}`,
    "--filter",
    "label=org.orbiopanel.kind=app",
    "--format",
    "{{.Names}}",
  ])
    .toString()
    .split("\n")
    .filter(Boolean)
}

function containerEnv(name: string): string[] {
  return JSON.parse(
    execFileSync("docker", ["inspect", "-f", "{{json .Config.Env}}", name]).toString(),
  ) as string[]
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
  try {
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
    const appId = new URL(page.url()).pathname.split("/").pop() ?? ""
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

    // Phase 2a step 3. A variable: saving restarts the live release on the
    // other port with it, and only the new container is left running.
    const log = page.getByRole("log", { name: "Job log" })
    await page.getByTestId("edit-env").click()
    const envSheet = page.getByRole("dialog", { name: "Environment variables" })
    await envSheet.getByTestId("add-env").click()
    await envSheet.getByLabel("Name of variable 1").fill("GREETING")
    await envSheet.getByLabel("Value of variable 1").fill("hello from e2e")
    await axe(page, "app variables sheet")
    await envSheet.getByRole("button", { name: "Save variables" }).click()
    await expect(page.getByText("Variables saved. The app is restarting with them.")).toBeVisible()
    await expect(log).toContainText("Restarting hello release 1", { timeout: 60_000 })
    await expect(log).toContainText("hello is live: release 1", { timeout: 180_000 })
    await expect(page.getByRole("row").filter({ hasText: "GREETING" })).toBeVisible()
    await expect.poll(() => appContainers(appId).length).toBe(1)
    expect(containerEnv(appContainers(appId)[0] ?? "")).toContain("GREETING=hello from e2e")
    await fetchEdge(domain, (a) => a.status === 200 && a.body.includes("Getting Started"))

    // A second deploy, then a rollback to release 1 without a rebuild.
    await expect(deployButton).toBeEnabled()
    await deployButton.click()
    await expect(log).toContainText("is live: release 2", { timeout: 600_000 })
    await expect(page.getByRole("row").filter({ hasText: "#2" })).toContainText("Live")
    await page.getByRole("button", { name: "Roll back to release #1" }).click()
    const rollback = page.getByRole("alertdialog", { name: "Roll back to release #1?" })
    await rollback.getByRole("button", { name: "Roll back" }).click()
    await expect(log).toContainText("Rolling hello back to release 1", { timeout: 60_000 })
    await expect(log).toContainText("hello is live: release 1", { timeout: 180_000 })
    await expect(log).not.toContainText("[build]")
    await expect(page.getByRole("row").filter({ hasText: "#1" })).toContainText("Live")
    await expect(page.getByRole("row").filter({ hasText: "#2" })).toContainText("Retired")
    await expect.poll(() => appContainers(appId).length).toBe(1)
    await fetchEdge(domain, (a) => a.status === 200 && a.body.includes("Getting Started"))

    // Phase 2a step 4. The running release's output streams into the logs
    // card (the sample prints a line when it starts listening), and the usage
    // and traffic charts are shown.
    const appLog = page.getByRole("log", { name: "Logs" })
    await expect(page.getByTestId("logs-state")).toContainText("Live: release 1", { timeout: 60_000 })
    await expect(appLog).not.toContainText("No output yet.", { timeout: 60_000 })
    await expect(page.getByRole("heading", { name: "Usage and traffic" })).toBeVisible()
    await page.mouse.move(0, 0)
    await axe(page, "app detail with logs and charts")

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

    expect(
      await page.evaluate(() => (window as unknown as { cspViolations: string[] }).cspViolations),
    ).toEqual([])
  } finally {
    // Even after a failure: a leaked account keeps its containers running.
    await deleteAccount(page, account, user.password)
  }
})
