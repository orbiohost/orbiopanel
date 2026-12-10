import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 2a step 1: apps are set up, not yet deployed. Runs against the real
// agent, which reports the Node.js versions of the app image.

test("an app is added, changed and deleted", async ({ page, user }) => {
  test.setTimeout(180_000)
  const account = `e2ea${Date.now().toString(36)}`.slice(0, 16)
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
    await page.goto("/apps")
    await expect(page.getByRole("heading", { name: "Apps", level: 1 })).toBeVisible()
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(page.getByText("No apps yet")).toBeVisible()
    const newApp = page.getByTestId("new-app")
    await expect(newApp).toBeEnabled()
    await expect.poll(() => newApp.evaluate((el) => getComputedStyle(el).opacity)).toBe("1")
    await axe(page, "apps (light)")

    await newApp.click()
    const sheet = page.getByRole("dialog", { name: "New app" })
    await sheet.getByLabel("Name", { exact: true }).fill("shop-api")
    // The browser checks the URL first; the API checks it again.
    await sheet.getByLabel("Repository URL").fill("ftp://github.com/acme/shop.git")
    await sheet.getByRole("button", { name: "Add app" }).click()
    await expect(sheet.getByText("Enter an https:// or SSH repository URL")).toBeVisible()
    await sheet.getByLabel("Repository URL").fill("https://github.com/acme/shop-api.git")
    await expect(sheet.getByLabel("Start command")).toHaveValue("npm start")
    await sheet.getByRole("combobox", { name: "Preset" }).click()
    await page.getByRole("option", { name: "Node.js with pnpm" }).click()
    await expect(sheet.getByLabel("Start command")).toHaveValue("pnpm start")
    await axe(page, "app form (light)")
    await sheet.getByRole("button", { name: "Add app" }).click()
    await expect(page.getByText("App added")).toBeVisible()

    const row = page.getByRole("row").filter({ hasText: "shop-api" })
    await expect(row).toContainText("github.com/acme/shop-api.git")
    await expect(row).toContainText("Not deployed")

    await row.getByRole("button", { name: "Actions for shop-api" }).click()
    await page.getByRole("menuitem", { name: "Edit" }).click()
    const edit = page.getByRole("dialog", { name: "Edit shop-api" })
    await edit.getByLabel("Branch").fill("release/2")
    await edit.getByRole("button", { name: "Save" }).click()
    await expect(page.getByText("Changes saved")).toBeVisible()
    await expect(row).toContainText("Branch release/2")

    await setPanelTheme(page, "dark")
    await axe(page, "apps (dark)")
    await setPanelTheme(page, "light")

    await row.getByRole("button", { name: "Actions for shop-api" }).click()
    await page.getByRole("menuitem", { name: "Delete" }).click()
    const confirm = page.getByRole("alertdialog")
    await confirm.getByRole("textbox").fill("shop-api")
    await confirm.getByRole("button", { name: "Delete" }).click()
    await expect(page.getByText("App deleted")).toBeVisible()
    await expect(page.getByText("No apps yet")).toBeVisible()

    expect(
      await page.evaluate(() => (window as unknown as { cspViolations: string[] }).cspViolations),
    ).toEqual([])
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
