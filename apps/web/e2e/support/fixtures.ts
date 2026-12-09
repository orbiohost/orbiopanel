import { test as base, expect, type Page } from "@playwright/test"

import { createAdmin, resetIpRateLimits, type TestUser } from "./stack"

export async function signIn(page: Page, user: TestUser) {
  await page.goto("/login")
  await page.getByLabel("Email").fill(user.email)
  await page.getByLabel("Password", { exact: true }).fill(user.password)
  await page.getByRole("button", { name: "Sign in", exact: true }).click()
}

export async function signOut(page: Page) {
  await page.getByTestId("user-menu").click()
  await page.getByRole("menuitem", { name: "Sign out" }).click()
  await expect(page).toHaveURL(/\/login$/)
}

/** Every test gets a brand-new admin, so tests never depend on each other. */
export const test = base.extend<{ user: TestUser }>({
  // Playwright requires the destructuring pattern, and calls the second
  // argument `use`; neither is React.
  // eslint-disable-next-line no-empty-pattern
  user: async ({}, provide) => {
    await resetIpRateLimits()
    await provide(createAdmin())
  },
})

export { expect }
