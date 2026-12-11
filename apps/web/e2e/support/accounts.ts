import type { Page } from "@playwright/test"

import { expect } from "./fixtures"

/** Creates a hosting account as an admin and waits until it is active. */
export async function createAccount(page: Page, name: string) {
  await page.goto("/settings/hosting-accounts")
  await page.getByTestId("new-account").click()
  await page.getByLabel("Account name").fill(name)
  await page.getByRole("button", { name: "Create account" }).click()
  // Search, so leftovers from earlier runs cannot push the row off page one.
  await page.getByRole("searchbox").fill(name)
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await expect(row.getByText("Active", { exact: true })).toBeVisible({ timeout: 60_000 })
}

/** Deletes a hosting account, confirming with the password if asked. */
export async function deleteAccount(page: Page, name: string, password: string) {
  await page.goto("/settings/hosting-accounts")
  await page.getByRole("searchbox").fill(name)
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await row.getByRole("button", { name: `Actions for ${name}` }).click()
  await page.getByRole("menuitem", { name: "Delete" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(name)
  await confirm.getByRole("button", { name: "Delete" }).click()
  const reauth = page.getByRole("dialog", { name: "Confirm it's you" })
  if (
    await reauth.waitFor({ state: "visible", timeout: 3_000 }).then(
      () => true,
      () => false,
    )
  ) {
    await reauth.getByLabel("Password", { exact: true }).fill(password)
    await reauth.getByRole("button", { name: "Confirm" }).click()
  }
  await expect(row).toHaveCount(0, { timeout: 60_000 })
}
