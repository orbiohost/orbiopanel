import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 3 step 3: a backup made with restic in the dev agent, browsed and
// restored, first into a new folder and then in place.

async function accountId(page: Page, account: string): Promise<string> {
  const { items } = (await (await page.request.get("/api/v1/accounts")).json()) as {
    items: { id: string; name: string }[]
  }
  return items.find((a) => a.name === account)?.id ?? ""
}

async function writeFile(page: Page, id: string, path: string, content: string, replace = false) {
  let version: string | undefined
  if (replace) {
    const cur = await page.request.get(
      `/api/v1/accounts/${id}/files/content?path=${encodeURIComponent(path)}`,
    )
    version = ((await cur.json()) as { entry: { version: string } }).entry.version
  }
  const { csrf_token } = (await (await page.request.get("/api/v1/auth/csrf")).json()) as {
    csrf_token: string
  }
  const res = await page.request.put(`/api/v1/accounts/${id}/files/content`, {
    headers: { "X-CSRF-Token": csrf_token, Origin: new URL(page.url()).origin },
    data: replace ? { path, content, version } : { path, content, create: true },
  })
  expect(res.status(), await res.text()).toBe(200)
}

async function readFile(page: Page, id: string, path: string): Promise<string> {
  const res = await page.request.get(`/api/v1/accounts/${id}/files/content?path=${encodeURIComponent(path)}`)
  if (res.status() !== 200) return `<${res.status()}>`
  return ((await res.json()) as { content: string }).content
}

test("an account is backed up, browsed and restored", async ({ page, user }) => {
  test.setTimeout(240_000)
  const account = `e2bk${Date.now().toString(36)}`.slice(0, 16)

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    const id = await accountId(page, account)
    await writeFile(page, id, "notes.txt", "first version\n")

    await page.goto(`/backups?account=${id}`)
    const now = page.getByTestId("backup-now")
    await expect(now).toBeEnabled()
    await axe(page, "backups")
    await now.click()
    await expect(page.getByText("Backup started")).toBeVisible()
    await expect(page.getByText("Finished", { exact: true })).toBeVisible({ timeout: 120_000 })
    const row = page.getByRole("row").filter({ hasText: "You" })
    await expect(row).toHaveCount(1)

    const { snapshots } = (await (await page.request.get(`/api/v1/accounts/${id}/backups`)).json()) as {
      snapshots: { snapshot_id: string }[]
    }
    const short = snapshots[0]?.snapshot_id.slice(0, 8) ?? ""
    await writeFile(page, id, "notes.txt", "second version\n", true)

    // Restore one file into a new folder.
    await row.getByTestId("browse-snapshot").click()
    const dialog = page.getByRole("dialog", { name: "Browse snapshot" })
    await expect(dialog.getByRole("listitem").filter({ hasText: "notes.txt" })).toBeVisible({
      timeout: 30_000,
    })
    await dialog.getByRole("button", { name: "Restore notes.txt" }).click()
    await expect(dialog.getByLabel("Into a new folder")).toBeChecked()
    await dialog.getByTestId("confirm-restore").click()
    await expect(page.getByText("Restore started")).toBeVisible()
    await expect
      .poll(() => readFile(page, id, `restored-${short}/notes.txt`), { timeout: 60_000 })
      .toBe("first version\n")
    expect(await readFile(page, id, "notes.txt")).toBe("second version\n")

    // Restore it in place.
    await row.getByTestId("browse-snapshot").click()
    await dialog.getByRole("button", { name: "Restore notes.txt" }).click()
    await dialog.getByLabel("In place").check()
    await dialog.getByTestId("confirm-restore").click()
    await expect.poll(() => readFile(page, id, "notes.txt"), { timeout: 60_000 }).toBe("first version\n")
  } finally {
    await deleteAccount(page, account, user.password)
  }
})
