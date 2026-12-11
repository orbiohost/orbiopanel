import type { Locator, Page } from "@playwright/test"

import { expect, formAlert, signIn, signOut, test } from "./support/fixtures"
import { totpCode } from "./support/totp"

async function typeCode(scope: Locator, code: string) {
  // The OTP field is one input behind six slots; a full code submits itself.
  await scope.getByRole("textbox").fill(code)
}

async function enableTotp(page: Page): Promise<{ secret: string; codes: string[]; usedAt: Date }> {
  await page.goto("/settings/security")
  await page.getByRole("button", { name: "Set up" }).click()
  const dialog = page.getByRole("dialog")
  const secretEl = dialog.getByTestId("totp-secret")
  await expect(secretEl).toHaveText(/^[A-Z2-7 ]{16,}$/)
  const secret = (await secretEl.innerText()).replace(/\s/g, "")
  const usedAt = new Date()
  await typeCode(dialog, totpCode(secret, usedAt))
  const codesList = page.getByTestId("backup-codes")
  await expect(codesList).toBeVisible()
  const codes = (await codesList.locator("li").allInnerTexts()).map((c) => c.trim())
  expect(codes).toHaveLength(10)
  await page.getByRole("button", { name: "I've saved them" }).click()
  await expect(page.getByText("On", { exact: true }).first()).toBeVisible()
  return { secret, codes, usedAt }
}

test("authenticator app: enrol, then sign in with a code", async ({ page, user }) => {
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  const { secret, usedAt } = await enableTotp(page)
  await signOut(page)

  await signIn(page, user)
  await expect(page).toHaveURL(/\/login\/2fa$/)
  // The code used for enrolment cannot be replayed; the next step's code works.
  await typeCode(page.getByRole("main"), totpCode(secret, new Date(usedAt.getTime() + 30_000)))
  await expect(page).toHaveURL(/\/dashboard$/)
})

test("backup codes work once", async ({ page, user }) => {
  await signIn(page, user)
  const { codes } = await enableTotp(page)
  await signOut(page)

  const code = codes[0] ?? ""
  for (const expectOk of [true, false]) {
    await signIn(page, user)
    await expect(page).toHaveURL(/\/login\/2fa$/)
    await page.getByRole("tab", { name: "Backup code" }).click()
    await page.getByRole("textbox", { name: "Backup code" }).fill(code.toLowerCase())
    await page.getByRole("button", { name: "Verify" }).click()
    if (expectOk) {
      await expect(page).toHaveURL(/\/dashboard$/)
      await signOut(page)
    } else {
      await expect(formAlert(page)).toHaveText("That code isn't right. Check it and try again.")
    }
  }
})

test("passkey: add one, then sign in with it (virtual authenticator)", async ({ page, user }) => {
  const cdp = await page.context().newCDPSession(page)
  await cdp.send("WebAuthn.enable")
  await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
    },
  })

  await signIn(page, user)
  await page.goto("/settings/security")
  await page.getByRole("button", { name: "Add passkey" }).click()
  await page.getByLabel("Name").fill("Test laptop")
  await page.getByRole("button", { name: "Continue" }).click()
  await expect(page.getByText("Passkey added.")).toBeVisible()
  await expect(page.getByRole("cell", { name: "Test laptop", exact: true })).toBeVisible()
  await signOut(page)

  await page.goto("/login")
  await page.getByRole("button", { name: "Sign in with a passkey" }).click()
  await expect(page).toHaveURL(/\/dashboard$/)
})
