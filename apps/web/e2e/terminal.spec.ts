import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Runs against the real agent and Docker: the shell is a real bash in the
// account's container.

/** Clicks "Open terminal" (or "Open again"), confirming the password if asked. */
async function openTerminal(page: Page, name: string, password: string) {
  await page.getByRole("button", { name }).click()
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
  await expect(page.getByText("Connected", { exact: true })).toBeVisible({ timeout: 30_000 })
}

test("a terminal opens a shell in the account's container", async ({ page, user }) => {
  test.setTimeout(240_000)
  const account = `e2et${Date.now().toString(36)}`.slice(0, 16)
  // Every CSP violation on the page. With ORBIO_WEB_MODE=prod (the strict
  // production CSP) this shows whether xterm.js really works under it.
  await page.addInitScript(() => {
    const w = window as unknown as { cspViolations: string[] }
    w.cspViolations = []
    document.addEventListener("securitypolicyviolation", (e) =>
      w.cspViolations.push(
        `${e.effectiveDirective} ${e.blockedURI} ${e.sample} @${e.sourceFile}:${e.lineNumber}`,
      ),
    )
  })

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    await page.goto("/terminal")
    await expect(page.getByRole("heading", { name: "Terminal", level: 1 })).toBeVisible()
    // The picker shows once the accounts have loaded, with the card.
    await expect(page.getByText(/^Terminal: /)).toBeVisible()
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(page.getByText(`Terminal: ${account}`)).toBeVisible()
    await axe(page, "terminal (light)")

    await openTerminal(page, "Open terminal", user.password)
    const screen = page.getByTestId("terminal").locator(".xterm-rows")

    // xterm's style elements carry the page's CSP nonce (patches/), so the
    // production CSP allows them.
    const nonces = await page.evaluate(() => {
      const page = document.querySelector<HTMLScriptElement>("script[nonce]")?.nonce ?? ""
      const styles = [...document.querySelectorAll<HTMLStyleElement>('[data-testid="terminal"] style')]
      return { page, styles: styles.map((s) => s.nonce) }
    })
    expect(nonces.page).not.toBe("")
    expect(nonces.styles.length).toBeGreaterThanOrEqual(2)
    for (const n of nonces.styles) expect(n).toBe(nonces.page)

    // A real shell, as the account's user (not root), in its home.
    await page.keyboard.type("echo U=$(id -u) H=$HOME\n")
    await expect(screen).toContainText(/U=[1-9]\d{4} H=\/home\/site/)
    await expect(screen).toContainText(`${account}:~$`)
    expect(
      await page.evaluate(() => (window as unknown as { cspViolations: string[] }).cspViolations),
    ).toEqual([])

    // The keyboard can leave the terminal.
    await page.keyboard.press("Control+Shift+L")
    await expect(page.getByRole("button", { name: "Close terminal" })).toBeFocused()
    await setPanelTheme(page, "dark")
    await axe(page, "terminal open (dark)")
    await setPanelTheme(page, "light")

    await page.getByRole("button", { name: "Close terminal" }).click()
    await expect(page.getByText("You closed the terminal.")).toBeVisible()

    // Opening again gives a new shell; its exit code is reported.
    await openTerminal(page, "Open again", user.password)
    await page.getByTestId("terminal").click()
    await page.keyboard.type("exit 3\n")
    await expect(page.getByText("The shell ended (exit code 3).")).toBeVisible()
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
