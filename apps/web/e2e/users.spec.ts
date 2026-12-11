import type { Page } from "@playwright/test"

import { axe } from "./support/axe"
import { expect, signIn, signOut, test } from "./support/fixtures"
import { waitForMessageTo } from "./support/mailpit"
import type { TestUser } from "./support/stack"

// Phase 5: an admin adds a reseller, the reseller a customer. Each chooses a
// password from the email, sees only what is theirs, and is shut out when
// told to.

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

async function join(page: Page, person: TestUser) {
  const mail = await waitForMessageTo(person.email)
  const link = /https?:\/\/\S+\/reset-password#token=[A-Za-z0-9_-]+/.exec(mail.text)?.[0]
  expect(link).toBeTruthy()
  await page.goto(link ?? "")
  await page.getByLabel("New password", { exact: true }).fill(person.password)
  await page.getByLabel("Confirm new password").fill(person.password)
  await page.getByRole("button", { name: "Set new password" }).click()
  await expect(page).toHaveURL(/\/login/)
  await signIn(page, person)
  await expect(page).toHaveURL(/\/dashboard$/)
}

async function choose(page: Page, email: string, item: string) {
  await page.getByRole("button", { name: `Actions for ${email}` }).click()
  await page.getByRole("menuitem", { name: item }).click()
}

async function remove(page: Page, email: string, password: string) {
  await choose(page, email, "Delete user")
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(email)
  await confirm.getByRole("button", { name: "Delete user" }).click()
  await confirmIdentity(page, password)
}

test("an admin adds a reseller, who adds a customer", async ({ page, user, browser }) => {
  test.setTimeout(180_000)
  const tag = Date.now().toString(36)
  const reseller = {
    name: `Reseller ${tag}`,
    email: `res-${tag}@example.com`,
    password: `reseller ${tag} passphrase`,
  }
  const customer = {
    name: `Customer ${tag}`,
    email: `cus-${tag}@example.com`,
    password: `customer ${tag} passphrase`,
  }
  const row = (p: Page, email: string) => p.getByRole("row").filter({ hasText: email })

  await signIn(page, user)
  await page.goto("/users")
  await page.getByTestId("add-user").click()
  const sheet = page.getByRole("dialog", { name: "Add user" })
  await sheet.getByLabel("Email").fill(reseller.email)
  await sheet.getByLabel("Name", { exact: true }).fill(reseller.name)
  await sheet.getByRole("combobox", { name: "Role" }).click()
  await page.getByRole("option", { name: "Reseller" }).click()
  await axe(page, "add user")
  await sheet.getByRole("button", { name: "Send invitation" }).click()
  await confirmIdentity(page, user.password)
  await expect(page.getByText(`Invitation sent to ${reseller.email}`)).toBeVisible()
  await page.getByRole("searchbox").fill(tag)
  await expect(row(page, reseller.email)).toContainText("Invited")

  const rctx = await browser.newContext()
  const cctx = await browser.newContext()
  const rp = await rctx.newPage()
  const cp = await cctx.newPage()
  try {
    // The reseller joins and adds a customer of their own.
    await join(rp, reseller)
    await rp.goto("/users")
    await expect(rp.getByRole("heading", { name: "Your customers" })).toBeVisible()
    await rp.getByTestId("add-user").click()
    const add = rp.getByRole("dialog", { name: "Add user" })
    await expect(add.getByRole("combobox", { name: "Role" })).toHaveCount(0)
    await add.getByLabel("Email").fill(customer.email)
    await add.getByLabel("Name", { exact: true }).fill(customer.name)
    await add.getByRole("button", { name: "Send invitation" }).click()
    await confirmIdentity(rp, reseller.password)
    await expect(row(rp, customer.email)).toBeVisible()
    await expect(row(rp, user.email)).toHaveCount(0)
    await axe(rp, "users (reseller)")

    // The customer joins, and has no Users page.
    await join(cp, customer)
    await expect(cp.getByRole("link", { name: "Databases", exact: true })).toBeVisible()
    await expect(cp.getByRole("link", { name: "Users", exact: true })).toHaveCount(0)
    await cp.goto("/users")
    await expect(cp.getByText("Only administrators and resellers manage users.")).toBeVisible()

    // The admin sees whose customer it is, and can start a hosting account.
    await page.reload()
    await page.getByRole("searchbox").fill(tag)
    await expect(row(page, customer.email)).toContainText(`Customer of ${reseller.name}`)
    await choose(page, customer.email, "New hosting account")
    await expect(
      page.getByRole("dialog", { name: "New hosting account" }).getByLabel("Owner's email"),
    ).toHaveValue(customer.email)

    // Sign-in off: out at once, and not back in until it is on again.
    await choose(rp, customer.email, "Turn sign-in off")
    await rp.getByRole("alertdialog").getByRole("button", { name: "Turn sign-in off" }).click()
    await confirmIdentity(rp, reseller.password)
    await expect(row(rp, customer.email)).toContainText("Sign-in off")
    await cp.goto("/dashboard")
    await expect(cp).toHaveURL(/\/login/)
    await signIn(cp, customer)
    await expect(cp.getByRole("alert").first()).toBeVisible()
    await expect(cp).toHaveURL(/\/login/)
    await choose(rp, customer.email, "Turn sign-in on")
    await confirmIdentity(rp, reseller.password)
    await expect(row(rp, customer.email)).toContainText("Active")
    await cp.goto("/login")
    await signIn(cp, customer)
    await expect(cp).toHaveURL(/\/dashboard$/)

    // A reseller with customers stays; without them, both can go.
    await page.goto("/users")
    await page.getByRole("searchbox").fill(tag)
    await remove(page, reseller.email, user.password)
    await expect(page.getByText("This reseller still has customers.")).toBeVisible()
    await remove(rp, customer.email, reseller.password)
    await expect(row(rp, customer.email)).toHaveCount(0)
    await remove(page, reseller.email, user.password)
    await expect(row(page, reseller.email)).toHaveCount(0)
    await rp.goto("/dashboard")
    await expect(rp).toHaveURL(/\/login/)
  } finally {
    await rctx.close()
    await cctx.close()
  }
  await signOut(page)
})
