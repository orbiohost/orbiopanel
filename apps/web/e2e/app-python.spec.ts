import { createAccount, deleteAccount } from "./support/accounts"
import { appContainers, containerEnv, containerImageTitle, fetchEdge } from "./support/apps"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 2b step 6: a Django app with the Django preset as it comes. The
// real agent clones Heroku's Python sample (Django with gunicorn and
// WhiteNoise), installs it into the release's own virtual environment,
// collects static files, runs migrate, and starts gunicorn on $PORT; the
// health check asks as the app's domain. DYNO=1 puts the sample in its
// production mode (any host, HTTPS redirect behind the proxy).
const REPO = "https://github.com/heroku/python-getting-started.git"

test("a Django app is deployed from Git with the Django preset", async ({ page, user }) => {
  test.setTimeout(900_000)
  const account = `e2ep${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}-py.example.test`
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    const newApp = page.getByTestId("new-app")
    await page.goto("/apps")
    await expect(newApp).toBeEnabled()
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(page.getByText("No apps yet")).toBeVisible()
    await newApp.click()
    const sheet = page.getByRole("dialog", { name: "New app" })
    await sheet.getByLabel("Name", { exact: true }).fill("blog")
    await sheet.getByRole("combobox", { name: "Runtime" }).click()
    await page.getByRole("option", { name: "Python" }).click()
    await expect(sheet.getByRole("combobox", { name: "Version" })).toHaveText("Python 3.15")
    await sheet.getByRole("combobox", { name: "Preset" }).click()
    await page.getByRole("option", { name: "Django" }).click()
    await expect(sheet.getByLabel("Release command")).toHaveValue("python manage.py migrate --noinput")
    await sheet.getByLabel("Repository URL").fill(REPO)
    await axe(page, "new Python app sheet")
    await sheet.getByRole("button", { name: "Add app" }).click()
    await expect(page.getByText("App added")).toBeVisible()
    await expect(page.getByRole("row").filter({ hasText: "blog" })).toContainText("Python 3.15")
    await page.getByRole("link", { name: "blog", exact: true }).click()
    await expect(page.getByRole("heading", { name: "blog", level: 1 })).toBeVisible()
    const appId = new URL(page.url()).pathname.split("/").pop() ?? ""

    await page.getByTestId("add-app-domain").click()
    const add = page.getByRole("dialog", { name: "Add domain" })
    await add.getByLabel("Domain", { exact: true }).fill(domain)
    await add.getByRole("button", { name: "Add domain" }).click()
    await expect(page.getByRole("row").filter({ hasText: domain })).toBeVisible({ timeout: 60_000 })

    // A variable before the first deploy: it applies on that deploy.
    await page.getByTestId("edit-env").click()
    const envSheet = page.getByRole("dialog", { name: "Environment variables" })
    await envSheet.getByTestId("add-env").click()
    await envSheet.getByLabel("Name of variable 1").fill("DYNO")
    await envSheet.getByLabel("Value of variable 1").fill("web.1")
    await envSheet.getByRole("button", { name: "Save variables" }).click()
    await expect(page.getByRole("row").filter({ hasText: "DYNO" })).toBeVisible()

    await page.getByTestId("deploy").click()
    const log = page.getByRole("log", { name: "Job log" })
    await expect(log).toContainText("Successfully installed", { timeout: 300_000 })
    await expect(log).toContainText(/static files? copied/, { timeout: 120_000 })
    await expect(log).toContainText("Applying", { timeout: 120_000 })
    await expect(log).toContainText(`checking ${domain}/`, { timeout: 120_000 })
    await expect(log).toContainText("blog is live: release 1", { timeout: 180_000 })

    const served = await fetchEdge(domain, (a) => a.status === 200)
    expect(served.body).toContain("Getting Started with Python")

    // The container: the Python image, the chosen version, the defaults
    // and the app's own variable.
    const [ctr] = appContainers(appId)
    expect(containerImageTitle(ctr ?? "")).toBe("orbiopanel-python")
    const env = containerEnv(ctr ?? "")
    for (const v of [
      "ORBIO_PYTHON_VERSION=3.15",
      "PYTHONUNBUFFERED=1",
      "FORWARDED_ALLOW_IPS=*",
      "DYNO=web.1",
    ]) {
      expect(env).toContain(v)
    }
    // gunicorn's own output reaches the logs card.
    await expect(page.getByRole("log", { name: "Logs" })).toContainText("Booting worker", { timeout: 60_000 })

    await page.goto("/apps")
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    const row = page.getByRole("row").filter({ hasText: "blog" })
    await row.getByRole("button", { name: "Actions for blog" }).click()
    await page.getByRole("menuitem", { name: "Delete" }).click()
    const confirm = page.getByRole("alertdialog")
    await confirm.getByRole("textbox").fill("blog")
    await confirm.getByRole("button", { name: "Delete" }).click()
    await expect(page.getByText("App deleted")).toBeVisible()
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
