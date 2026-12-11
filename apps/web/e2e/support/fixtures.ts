import { test as base, expect, type Page } from "@playwright/test"

import { createAdmin, resetIpRateLimits, type TestUser } from "./stack"

/**
 * Submits the sign-in form and waits for the result: after a success, until
 * the page has left /login (for the dashboard or the 2FA step); after a
 * refusal, until the API has answered. Without this, a test that navigates
 * or clicks right after signing in races the request and the redirect.
 */
export async function signIn(page: Page, user: TestUser) {
  // Stay on a login page that is already open, so its ?next= is kept.
  if (new URL(page.url()).pathname !== "/login") await page.goto("/login")
  await page.getByLabel("Email").fill(user.email)
  await page.getByLabel("Password", { exact: true }).fill(user.password)
  const answered = page.waitForResponse(
    (r) => new URL(r.url()).pathname === "/api/v1/auth/login" && r.request().method() === "POST",
  )
  await page.getByRole("button", { name: "Sign in", exact: true }).click()
  const res = await answered
  if (res.ok()) await page.waitForURL((u) => u.pathname !== "/login")
}

/** The form's error message (Next.js also renders an empty role="alert" route announcer). */
export const formAlert = (page: Page) => page.locator('[role="alert"][data-slot="alert"]')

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
