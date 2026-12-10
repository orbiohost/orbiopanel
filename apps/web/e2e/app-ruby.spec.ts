import { randomBytes } from "node:crypto"

import { createAccount, deleteAccount } from "./support/accounts"
import { appContainers, containerEnv, containerImageTitle, fetchEdge } from "./support/apps"
import { expect, signIn, test } from "./support/fixtures"

// Phase 2b step 7: a Rails app with the Rails preset. The real agent clones
// Heroku's Ruby sample (Rails 8 with puma and propshaft), bundles its gems
// into the release (vendor/bundle, native ones compiled in the build
// container), precompiles assets without the app's secret, and starts puma
// with the app's own config on $PORT. The sample uses PostgreSQL, which the
// panel does not offer (PLAN P2-D10), so the release command (db:migrate) is
// cleared; its home page needs no database. It has no /up route, so the
// health check asks for /.
const REPO = "https://github.com/heroku/ruby-getting-started.git"

test("a Rails app is deployed from Git with the Rails preset", async ({ page, user }) => {
  test.setTimeout(900_000)
  const account = `e2er${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}-rb.example.test`
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    const newApp = page.getByTestId("new-app")
    const chooseAccount = async () => {
      await page.goto("/apps")
      await expect(newApp).toBeEnabled()
      if (await picker.isVisible()) {
        await picker.click()
        await page.getByRole("option", { name: account, exact: true }).click()
      }
    }
    await chooseAccount()
    await expect(page.getByText("No apps yet")).toBeVisible()
    await newApp.click()
    const sheet = page.getByRole("dialog", { name: "New app" })
    await sheet.getByLabel("Name", { exact: true }).fill("store")
    await sheet.getByRole("combobox", { name: "Runtime" }).click()
    await page.getByRole("option", { name: "Ruby", exact: true }).click()
    await expect(sheet.getByRole("combobox", { name: "Version" })).toHaveText("Ruby 4.0")
    await sheet.getByRole("combobox", { name: "Preset" }).click()
    await page.getByRole("option", { name: "Ruby on Rails" }).click()
    await expect(sheet.getByLabel("Health check path")).toHaveValue("/up")
    await sheet.getByLabel("Release command").fill("")
    await sheet.getByLabel("Health check path").fill("/")
    await sheet.getByLabel("Repository URL").fill(REPO)
    await sheet.getByRole("button", { name: "Add app" }).click()
    await expect(page.getByText("App added")).toBeVisible()
    await expect(page.getByRole("row").filter({ hasText: "store" })).toContainText("Ruby 4.0")
    await page.getByRole("link", { name: "store", exact: true }).click()
    await expect(page.getByRole("heading", { name: "store", level: 1 })).toBeVisible()
    const appId = new URL(page.url()).pathname.split("/").pop() ?? ""

    await page.getByTestId("add-app-domain").click()
    const add = page.getByRole("dialog", { name: "Add domain" })
    await add.getByLabel("Domain", { exact: true }).fill(domain)
    await add.getByRole("button", { name: "Add domain" }).click()
    await expect(page.getByRole("row").filter({ hasText: domain })).toBeVisible({ timeout: 60_000 })

    await page.getByTestId("edit-env").click()
    const envSheet = page.getByRole("dialog", { name: "Environment variables" })
    await envSheet.getByTestId("add-env").click()
    await envSheet.getByLabel("Name of variable 1").fill("SECRET_KEY_BASE")
    await envSheet.getByLabel("Value of variable 1").fill(randomBytes(32).toString("hex"))
    await envSheet.getByRole("button", { name: "Save variables" }).click()
    await expect(page.getByRole("row").filter({ hasText: "SECRET_KEY_BASE" })).toBeVisible()

    await page.getByTestId("deploy").click()
    const log = page.getByRole("log", { name: "Job log" })
    await expect(log).toContainText("Bundle complete!", { timeout: 600_000 })
    await expect(log).toContainText("store is live: release 1", { timeout: 300_000 })

    const served = await fetchEdge(domain, (a) => a.status === 200)
    expect(served.body).toContain("Ruby")

    const [ctr] = appContainers(appId)
    expect(containerImageTitle(ctr ?? "")).toBe("orbiopanel-ruby")
    const env = containerEnv(ctr ?? "")
    for (const v of ["ORBIO_RUBY_VERSION=4.0", "RAILS_ENV=production", "RAILS_LOG_TO_STDOUT=1"]) {
      expect(env).toContain(v)
    }
    expect(env).not.toContain("SECRET_KEY_BASE_DUMMY=1")
    await expect(page.getByRole("log", { name: "Logs" })).toContainText("Puma", { timeout: 60_000 })

    await chooseAccount()
    const row = page.getByRole("row").filter({ hasText: "store" })
    await row.getByRole("button", { name: "Actions for store" }).click()
    await page.getByRole("menuitem", { name: "Delete" }).click()
    const confirm = page.getByRole("alertdialog")
    await confirm.getByRole("textbox").fill("store")
    await confirm.getByRole("button", { name: "Delete" }).click()
    await expect(page.getByText("App deleted")).toBeVisible()
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
