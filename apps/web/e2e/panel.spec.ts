import { expect, signIn, test } from "./support/fixtures"

test("revoking another session signs that browser out", async ({ browser, page, user }) => {
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)

  const other = await browser.newContext()
  const otherPage = await other.newPage()
  await signIn(otherPage, user)
  await expect(otherPage).toHaveURL(/\/dashboard$/)

  await page.goto("/settings/sessions")
  await expect(page.getByText("This device")).toBeVisible()
  await page.getByRole("button", { name: "Sign out", exact: true }).first().click()
  await page.getByRole("alertdialog").getByRole("button", { name: "Sign out" }).click()
  await expect(page.getByText("1 session signed out.")).toBeVisible()

  await otherPage.goto("/dashboard")
  await expect(otherPage).toHaveURL(/\/login/)
  await other.close()
})

test("theme choice applies at once and follows the profile", async ({ page, user }) => {
  await signIn(page, user)
  await page.getByTestId("theme-toggle").click()
  await page.getByRole("menuitemradio", { name: "Dark" }).click()
  await expect(page.locator("html")).toHaveClass(/\bdark\b/)

  // A fresh browser picks the saved theme up from the profile.
  await page.context().clearCookies()
  await page.evaluate(() => localStorage.clear())
  await signIn(page, user)
  await expect(page.locator("html")).toHaveClass(/\bdark\b/)
})

test("Hindi: the whole interface switches and stays switched", async ({ page, user }) => {
  await signIn(page, user)
  await page.getByTestId("language-switch").click()
  await page.getByRole("menuitemradio", { name: "हिन्दी" }).click()
  await expect(page.locator("html")).toHaveAttribute("lang", "hi")
  await expect(page.getByRole("heading", { name: `नमस्ते, ${user.name}` })).toBeVisible()
  await page.reload()
  await expect(page.getByRole("link", { name: "सेटिंग्स" })).toBeVisible()
})

test("command palette navigates with the keyboard", async ({ page, user }) => {
  await signIn(page, user)
  await page.keyboard.press("Control+K")
  await page.getByPlaceholder("Type a page or an action…").fill("sess")
  await page.keyboard.press("Enter")
  await expect(page).toHaveURL(/\/settings\/sessions$/)
})

test("sections that arrive later say so, with no fake data", async ({ page, user }) => {
  await signIn(page, user)
  await page.goto("/wordpress")
  await expect(page.getByText("Available in Phase 1")).toBeVisible()
  await page.goto("/email")
  await expect(page.getByText("Available in Phase 4")).toBeVisible()
})

test("diagnostics job streams its log live", async ({ page, user }) => {
  await signIn(page, user)
  await page.goto("/dashboard")
  await expect(page.getByText("Operating system")).toBeVisible() // real data from the agent

  await page.goto("/settings/diagnostics")
  await page.getByTestId("run-diagnostics").click()
  const status = page.getByTestId("job-status")
  await expect(status).toHaveAttribute("data-status", "succeeded", { timeout: 30_000 })
  const log = page.getByRole("log", { name: "Job log" })
  await expect(log).toContainText(/postgres/i)
  await expect(log).toContainText(/audit/i)
})
