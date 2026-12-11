import type { Page } from "@playwright/test"

import { deleteAccount } from "./support/accounts"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"
import { waitForMessageTo } from "./support/mailpit"

// Phase 5: an admin gives a reseller an allowance; the reseller makes a
// package and a hosting account within it, and cannot lift a suspension of
// the admin's.

async function confirmIdentity(page: Page, password: string) {
  const reauth = page.getByRole("dialog", { name: "Confirm it's you" })
  const asked = await reauth.waitFor({ state: "visible", timeout: 2_000 }).then(
    () => true,
    () => false,
  )
  if (!asked) return
  await reauth.getByLabel("Password", { exact: true }).fill(password)
  await reauth.getByRole("button", { name: "Confirm" }).click()
}

async function choose(page: Page, name: string, item: string) {
  await page.getByRole("button", { name: `Actions for ${name}` }).click()
  await page.getByRole("menuitem", { name: item }).click()
}

test("a reseller hosts within the allowance an admin gives", async ({ page, user, browser }) => {
  test.setTimeout(240_000)
  const tag = Date.now().toString(36)
  const account = `e2rs${tag}`.slice(0, 16)
  const reseller = {
    name: `Reseller ${tag}`,
    email: `res-${tag}@example.com`,
    password: `reseller ${tag} passphrase`,
  }

  await signIn(page, user)
  await page.goto("/users")
  await page.getByTestId("add-user").click()
  const sheet = page.getByRole("dialog", { name: "Add user" })
  await sheet.getByLabel("Email").fill(reseller.email)
  await sheet.getByLabel("Name", { exact: true }).fill(reseller.name)
  await sheet.getByRole("combobox", { name: "Role" }).click()
  await page.getByRole("option", { name: "Reseller" }).click()
  await sheet.getByRole("button", { name: "Send invitation" }).click()
  await confirmIdentity(page, user.password)
  await expect(page.getByText(`Invitation sent to ${reseller.email}`)).toBeVisible()
  await page.getByRole("searchbox").fill(tag)

  const ctx = await browser.newContext()
  const rp = await ctx.newPage()
  const row = (p: Page) => p.getByRole("row", { name: new RegExp(`\\b${account}\\b`) })
  try {
    const mail = await waitForMessageTo(reseller.email)
    const link = /https?:\/\/\S+\/reset-password#token=[A-Za-z0-9_-]+/.exec(mail.text)?.[0]
    await rp.goto(link ?? "")
    await rp.getByLabel("New password", { exact: true }).fill(reseller.password)
    await rp.getByLabel("Confirm new password").fill(reseller.password)
    await rp.getByRole("button", { name: "Set new password" }).click()
    await expect(rp).toHaveURL(/\/login/)
    await signIn(rp, reseller)

    // Nothing is given out yet.
    await rp.goto("/settings/hosting-accounts")
    await expect(rp.getByText("Ask your provider for an allowance.")).toBeVisible()
    await expect(rp.getByRole("button", { name: "Check against server" })).toHaveCount(0)

    // The admin allows one account with a gigabyte.
    await choose(page, reseller.email, "Allowance")
    const allow = page.getByRole("dialog", { name: `Allowance for ${reseller.name}` })
    await allow.getByLabel("Hosting accounts").fill("1")
    await allow.getByLabel("Disk space").fill("1024")
    await axe(page, "allowance")
    await allow.getByRole("button", { name: "Save" }).click()
    await expect(page.getByText(`Allowance of ${reseller.name} was saved`)).toBeVisible()

    // The reseller's first package, then an account with it.
    await rp.reload()
    await rp.getByRole("link", { name: "Create a package" }).click()
    await rp.getByTestId("new-package").click()
    const pkg = rp.getByRole("dialog", { name: "New package" })
    await pkg.getByLabel("Name").fill("Basic")
    await pkg.getByLabel("Sites").fill("2")
    await pkg.getByLabel("Disk space").fill("2048")
    await pkg.getByRole("button", { name: "Create package" }).click()
    await expect(rp.getByRole("row").filter({ hasText: "Basic" })).toBeVisible()

    await rp.goto("/settings/hosting-accounts")
    await rp.getByTestId("new-account").click()
    const create = rp.getByRole("dialog", { name: "New hosting account" })
    await create.getByLabel("Account name").fill(account)
    await create.getByRole("button", { name: "Create account" }).click()
    await expect(create.getByText("This field is required")).toBeVisible()
    await create.getByRole("combobox", { name: "Package" }).click()
    await rp.getByRole("option", { name: "Basic" }).click()
    await create.getByRole("button", { name: "Create account" }).click()
    await expect(rp.getByText("This is more disk space than your allowance permits.")).toBeVisible()

    await rp.goto("/settings/packages")
    await choose(rp, "Basic", "Edit")
    const edit = rp.getByRole("dialog", { name: "Edit package" })
    await edit.getByLabel("Disk space").fill("1024")
    await edit.getByRole("button", { name: "Save" }).click()
    await expect(rp.getByRole("row").filter({ hasText: "Basic" })).toContainText("1,024 MB")

    await rp.goto("/settings/hosting-accounts")
    await rp.getByTestId("new-account").click()
    await create.getByLabel("Account name").fill(account)
    await create.getByRole("combobox", { name: "Package" }).click()
    await rp.getByRole("option", { name: "Basic" }).click()
    await create.getByRole("button", { name: "Create account" }).click()
    await expect(row(rp).getByText("Active", { exact: true })).toBeVisible({ timeout: 60_000 })
    const card = rp.getByRole("region", { name: "Your allowance" })
    await expect(card.getByText("1 of 1", { exact: true })).toBeVisible()
    await expect(card.getByText("1,024 of 1,024", { exact: true })).toBeVisible()
    await axe(rp, "hosting accounts (reseller)")

    // Suspended by the reseller, the admin can keep it so.
    await choose(rp, account, "Suspend")
    await rp.getByRole("alertdialog").getByRole("button", { name: "Suspend" }).click()
    await expect(row(rp).getByText("Suspended", { exact: true })).toBeVisible({ timeout: 60_000 })
    await page.goto("/settings/hosting-accounts")
    await page.getByRole("searchbox").fill(account)
    await expect(row(page)).toContainText("Basic")
    await expect(row(page)).toContainText("by the reseller")
    await choose(page, account, "Keep suspended")
    await expect(row(page).getByText("by the reseller")).toHaveCount(0)
    await expect(row(page).getByText("Suspended", { exact: true })).toBeVisible({ timeout: 60_000 })
    await rp.reload()
    await expect(row(rp)).toContainText("by the administrator")
    await expect(row(rp).getByRole("button", { name: `Actions for ${account}` })).toHaveCount(0)
    await choose(page, account, "Resume")
    await expect(row(page).getByText("Active", { exact: true })).toBeVisible({ timeout: 60_000 })
    await deleteAccount(rp, account, reseller.password)
    await expect(rp.getByText("0 of 1", { exact: true })).toBeVisible()
  } finally {
    await page.goto("/settings/hosting-accounts")
    await page.getByRole("searchbox").fill(account)
    await expect(page.getByRole("table")).toBeVisible()
    if (await row(page).isVisible()) await deleteAccount(page, account, user.password)
    await page.goto("/users")
    await page.getByRole("searchbox").fill(tag)
    await choose(page, reseller.email, "Delete user")
    const confirm = page.getByRole("alertdialog")
    await confirm.getByRole("textbox").fill(reseller.email)
    await confirm.getByRole("button", { name: "Delete user" }).click()
    await confirmIdentity(page, user.password)
    await expect(page.getByRole("row").filter({ hasText: reseller.email })).toHaveCount(0)
    await ctx.close()
  }
})
