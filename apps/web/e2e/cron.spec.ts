import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Runs against the real agent and Docker: the job runs in the account's
// container, started by supercronic on the next whole minute.

test("a cron job runs in the account's container and records its output", async ({ page, user }) => {
  test.setTimeout(300_000)
  const account = `e2ec${Date.now().toString(36)}`.slice(0, 16)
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
    await page.goto("/cron")
    await expect(page.getByRole("heading", { name: "Cron", level: 1 })).toBeVisible()
    await expect(page.getByRole("heading", { name: "Cron jobs", level: 2 })).toBeVisible()
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(page.getByText("No cron jobs yet")).toBeVisible()
    // The button fades in once the list has loaded; check it fully drawn.
    const newJob = page.getByTestId("new-cron-job")
    await expect(newJob).toBeEnabled()
    await expect.poll(() => newJob.evaluate((el) => getComputedStyle(el).opacity)).toBe("1")
    await axe(page, "cron (light)")

    // A schedule that can never run is caught while typing.
    await page.getByTestId("new-cron-job").click()
    const sheet = page.getByRole("dialog", { name: "New cron job" })
    await sheet.getByLabel("Schedule").fill("0 0 30 2 *")
    await expect(sheet.getByTestId("cron-preview")).toContainText("never runs")

    await sheet.getByRole("combobox", { name: "How often" }).click()
    await page.getByRole("option", { name: "Every minute", exact: true }).click()
    await expect(sheet.getByLabel("Schedule")).toHaveValue("* * * * *")
    await expect(sheet.getByTestId("cron-preview")).toContainText("Next runs")
    await sheet.getByLabel("Command").fill(`echo "U=$(id -u) H=$HOME"; php -r 'echo "P=", 6*7, "\\n";'`)
    await sheet.getByLabel("Notify me when it fails").check()
    await axe(page, "cron job form (light)")
    await sheet.getByRole("button", { name: "Add job" }).click()
    await expect(page.getByText("Cron job added")).toBeVisible()

    const row = page.getByRole("row").filter({ hasText: "echo" })
    await expect(row).toContainText("* * * * *")
    await expect(row).toContainText("Every minute")

    // The run history shows the first run once it has happened.
    await row.getByRole("button", { name: /^Actions for / }).click()
    await page.getByRole("menuitem", { name: "Run history" }).click()
    const history = page.getByRole("dialog", { name: "Run history" })
    await expect(async () => {
      await history.getByRole("button", { name: "Refresh" }).click()
      await expect(history.getByText("Succeeded").first()).toBeVisible({ timeout: 2_000 })
    }).toPass({ timeout: 150_000, intervals: [5_000] })
    const output = history.getByTestId("cron-runs").locator("pre").first()
    await expect(output).toContainText(/U=[1-9]\d{4} H=\/home\/site/)
    await expect(output).toContainText("P=42")
    await axe(page, "cron run history (light)")
    await history.getByRole("button", { name: "Close" }).first().click()
    // The theme menu cannot be reached behind a dialog: check dark mode on
    // the list, which now shows the last run.
    await setPanelTheme(page, "dark")
    await expect(row).toContainText("Succeeded")
    await axe(page, "cron (dark)")
    await setPanelTheme(page, "light")

    // Turned off, it has no next run; then it is deleted.
    await row.getByRole("switch").click()
    await expect(page.getByText("Job turned off")).toBeVisible()
    await expect(row).toContainText("Off")
    await row.getByRole("button", { name: /^Actions for / }).click()
    await page.getByRole("menuitem", { name: "Delete job" }).click()
    await page.getByRole("alertdialog").getByRole("button", { name: "Delete job" }).click()
    await expect(page.getByText("Cron job deleted")).toBeVisible()
    await expect(page.getByText("No cron jobs yet")).toBeVisible()

    expect(
      await page.evaluate(() => (window as unknown as { cspViolations: string[] }).cspViolations),
    ).toEqual([])
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
