import { expect, signIn, test } from "./support/fixtures"

// Runs against the real root agent: each step creates or changes a real
// Linux user (h_<name>) under /srv/orbiopanel-dev in development, or the CI runner.

test("admin creates, suspends, resumes and deletes a hosting account", async ({ page, user }) => {
  test.setTimeout(120_000)
  const name = `e2e${Date.now().toString(36)}`.slice(0, 16)

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await page.goto("/settings/hosting-accounts")

  // Create
  await page.getByTestId("new-account").click()
  await page.getByLabel("Account name").fill(name)
  await page.getByRole("button", { name: "Create account" }).click()
  // Search, so accounts left by earlier runs cannot push the row off page one.
  await page.getByRole("searchbox").fill(name)
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await expect(row.getByText("Active", { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(row).toContainText(`h_${name}`)
  const log = page.getByRole("log", { name: "Job log" })
  await expect(log).toContainText("Created user and home directory")
  // Phase 1a step 2: each account gets its own web server container.
  await expect(log).toContainText("Container created from")

  const openActions = () => row.getByRole("button", { name: `Actions for ${name}` }).click()

  // Suspend (asks for confirmation)
  await openActions()
  await page.getByRole("menuitem", { name: "Suspend" }).click()
  await page.getByRole("alertdialog").getByRole("button", { name: "Suspend" }).click()
  await expect(row.getByText("Suspended", { exact: true })).toBeVisible({ timeout: 30_000 })

  // Resume
  await openActions()
  await page.getByRole("menuitem", { name: "Resume" }).click()
  await expect(row.getByText("Active", { exact: true })).toBeVisible({ timeout: 30_000 })

  // Delete: type the name; the API also requires a sign-in confirmation from
  // the last 5 minutes. Signing in counts, so the password prompt appears
  // only on a slow run.
  await openActions()
  await page.getByRole("menuitem", { name: "Delete" }).click()
  const confirm = page.getByRole("alertdialog")
  const del = confirm.getByRole("button", { name: "Delete" })
  await expect(del).toBeDisabled()
  await confirm.getByRole("textbox").fill(name)
  await del.click()
  const reauth = page.getByRole("dialog", { name: "Confirm it's you" })
  const asked = await reauth.waitFor({ state: "visible", timeout: 3_000 }).then(
    () => true,
    () => false,
  )
  if (asked) {
    await reauth.getByLabel("Password", { exact: true }).fill(user.password)
    await reauth.getByRole("button", { name: "Confirm" }).click()
  }
  await expect(row).toHaveCount(0, { timeout: 60_000 })
  await expect(log).toContainText("Container, network and server config removed")
  await expect(log).toContainText("Removed from the server")
})

test("account names are checked before anything is sent", async ({ page, user }) => {
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await page.goto("/settings/hosting-accounts")
  await page.getByTestId("new-account").click()
  await page.getByLabel("Account name").fill("Bad-Name")
  await page.getByRole("button", { name: "Create account" }).click()
  await expect(page.getByText("Use 3–16 lowercase letters and digits, starting with a letter.")).toBeVisible()
})
