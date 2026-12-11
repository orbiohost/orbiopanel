import { createAccount, deleteAccount } from "./support/accounts"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 5: a package is made, given to a hosting account, seen on the
// dashboard, felt at its limit, changed and deleted.
test("a package limits what a hosting account may have", async ({ page, user }) => {
  test.setTimeout(240_000)
  const tag = Date.now().toString(36)
  const account = `e2pk${tag}`.slice(0, 16)
  const name = `Starter ${tag}`

  await signIn(page, user)
  await page.goto("/settings/packages")
  // The development server's file system has no quotas, and the page says so.
  await expect(page.getByText("Disk limits are only measured on this server.")).toBeVisible()
  await page.getByTestId("new-package").click()
  const sheet = page.getByRole("dialog", { name: "New package" })
  await sheet.getByLabel("Name").fill(name)
  await sheet.getByLabel("Sites").fill("many")
  await sheet.getByRole("button", { name: "Create package" }).click()
  await expect(
    sheet.getByText("Enter a whole number within the limits shown, or leave it empty."),
  ).toBeVisible()
  await sheet.getByLabel("Sites").fill("5")
  await sheet.getByLabel("Databases").fill("0")
  await sheet.getByLabel("Disk space").fill("2048")
  await axe(page, "new package")
  await sheet.getByRole("button", { name: "Create package" }).click()
  const row = page.getByRole("row").filter({ hasText: name })
  await expect(row).toContainText("2,048 MB")
  await axe(page, "packages")

  await createAccount(page, account)
  try {
    const accountRow = page.getByRole("row", { name: new RegExp(`\\b${account}\\b`) })
    await page.getByRole("button", { name: `Actions for ${account}` }).click()
    await page.getByRole("menuitem", { name: "Change package" }).click()
    const change = page.getByRole("dialog", { name: `Package for ${account}` })
    await change.getByRole("combobox", { name: "Package" }).click()
    await page.getByRole("option", { name }).click()
    await change.getByRole("button", { name: "Save" }).click()
    await expect(accountRow).toContainText(name)
    const log = page.getByRole("log", { name: "Job log" })
    await expect(log).toContainText("Disk limit: 2048 MB, only measured", { timeout: 60_000 })
    await expect(page.getByText("Succeeded")).toBeVisible({ timeout: 60_000 })

    // The dashboard shows what is left; the limit holds.
    const id = await page.evaluate(async (n) => {
      const r = (await (await fetch("/api/v1/accounts")).json()) as { items: { id: string; name: string }[] }
      return r.items.find((a) => a.name === n)?.id
    }, account)
    await page.goto(`/dashboard?account=${id ?? ""}`)
    const usage = page.getByRole("region", { name: "Package" })
    await expect(usage.getByText(`Package: ${name}`)).toBeVisible()
    await expect(usage.getByText("0 of 5", { exact: true })).toBeVisible()
    await expect(usage.getByText("Not included")).toBeVisible()

    // In use it cannot go; more memory is applied to its account.
    await page.goto("/settings/packages")
    await page.getByRole("searchbox").fill(tag)
    await page.getByRole("button", { name: `Actions for ${name}` }).click()
    await page.getByRole("menuitem", { name: "Delete" }).click()
    await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click()
    await expect(page.getByText("Hosting accounts still have this package.")).toBeVisible()
    await page.getByRole("button", { name: `Actions for ${name}` }).click()
    await page.getByRole("menuitem", { name: "Edit" }).click()
    const edit = page.getByRole("dialog", { name: "Edit package" })
    await expect(edit.getByText("1 hosting account")).toBeVisible()
    await edit.getByLabel("Memory").fill("512")
    await edit.getByRole("button", { name: "Save" }).click()
    await expect(page.getByText("Succeeded")).toBeVisible({ timeout: 60_000 })
  } finally {
    await deleteAccount(page, account, user.password)
  }
  await page.goto("/settings/packages")
  await page.getByRole("searchbox").fill(tag)
  await page.getByRole("button", { name: `Actions for ${name}` }).click()
  await page.getByRole("menuitem", { name: "Delete" }).click()
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click()
  await expect(row).toHaveCount(0)
})
