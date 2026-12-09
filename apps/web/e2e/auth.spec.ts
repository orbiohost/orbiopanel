import { expect, signIn, signOut, test } from "./support/fixtures"
import { waitForMessageTo } from "./support/mailpit"

test("password sign-in lands on the dashboard; sign-out ends the session", async ({ page, user }) => {
  await page.goto("/settings/security")
  await expect(page).toHaveURL(/\/login\?next=%2Fsettings%2Fsecurity/)
  await signIn(page, user)
  // Returns to the page the user first asked for.
  await expect(page).toHaveURL(/\/settings\/security$/)
  await page.goto("/dashboard")
  await expect(page.getByRole("heading", { name: `Hello, ${user.name}` })).toBeVisible()

  await signOut(page)
  await page.goto("/dashboard")
  await expect(page).toHaveURL(/\/login/)
})

test("a wrong password shows one generic message", async ({ page, user }) => {
  await signIn(page, { ...user, password: "definitely not it" })
  await expect(page.getByRole("alert")).toHaveText("That email and password don't match.")
  // An unknown account gets exactly the same answer.
  await signIn(page, { ...user, email: "nobody-here@example.com" })
  await expect(page.getByRole("alert")).toHaveText("That email and password don't match.")
})

test("repeated failures are rate limited and lock the account", async ({ page, user }) => {
  for (let i = 0; i < 5; i++) {
    await signIn(page, { ...user, password: `wrong ${i}` })
    await expect(page.getByRole("alert")).toBeVisible()
  }
  // Even the right password is refused now.
  await signIn(page, user)
  await expect(page.getByRole("alert")).toContainText(/Too many attempts|don't match/)
  await expect(page).toHaveURL(/\/login/)
})

test("open redirects through ?next are refused", async ({ page, user }) => {
  await page.goto("/login?next=//evil.example/")
  await page.getByLabel("Email").fill(user.email)
  await page.getByLabel("Password", { exact: true }).fill(user.password)
  await page.getByRole("button", { name: "Sign in", exact: true }).click()
  await expect(page).toHaveURL(/\/dashboard$/)
})

test("password reset by email", async ({ page, user }) => {
  await page.goto("/forgot-password")
  await page.getByLabel("Email").fill(user.email)
  await page.getByRole("button", { name: "Send reset link" }).click()
  await expect(page.getByText("Check your inbox")).toBeVisible()

  const mail = await waitForMessageTo(user.email)
  const link = /https?:\/\/\S+\/reset-password#token=[A-Za-z0-9_-]+/.exec(mail.text)?.[0]
  expect(link, "reset link in the email").toBeTruthy()
  await page.goto(link ?? "")
  // The token is read from the fragment and wiped from the address bar.
  await expect(page).toHaveURL(/\/reset-password$/)

  const fresh = "a brand new passphrase 2026"
  await page.getByLabel("New password", { exact: true }).fill(fresh)
  await page.getByLabel("Confirm new password").fill(fresh)
  await page.getByRole("button", { name: "Set new password" }).click()
  await expect(page).toHaveURL(/\/login$/)

  await signIn(page, { ...user, password: fresh })
  await expect(page).toHaveURL(/\/dashboard$/)
})
