import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"
import { devS3, devS3Files } from "./support/stack"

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

// Phase 3 step 4: a snapshot carries the panel-settings manifest and the
// database dumps; one database is restored from it, with a safety copy.
test("a database is restored from a snapshot", async ({ page, user }) => {
  test.setTimeout(240_000)
  const account = `e2bd${Date.now().toString(36)}`.slice(0, 16)

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    const id = await accountId(page, account)
    await page.goto(`/databases?account=${id}`)
    await page.getByTestId("new-database").click()
    await page.getByRole("dialog").getByLabel("Name").fill("wp")
    await page.getByRole("dialog").getByRole("button", { name: "Create", exact: true }).click()
    await expect(page.getByRole("row").filter({ hasText: `${account}_wp` })).toHaveCount(1, {
      timeout: 30_000,
    })

    await page.goto(`/backups?account=${id}`)
    await page.getByTestId("backup-now").click()
    await expect(page.getByText("Finished", { exact: true })).toBeVisible({ timeout: 120_000 })
    const row = page.getByRole("row").filter({ hasText: "You" })
    await expect(row).toContainText("wp")

    // The manifest is in the snapshot, next to the dump.
    await row.getByTestId("browse-snapshot").click()
    const browse = page.getByRole("dialog", { name: "Browse snapshot" })
    await browse.getByRole("button", { name: ".orbio-backup", exact: true }).click()
    await expect(browse.getByRole("listitem").filter({ hasText: "manifest.json" })).toBeVisible({
      timeout: 30_000,
    })
    await page.keyboard.press("Escape")

    await row.getByTestId("restore-database").click()
    const dialog = page.getByRole("dialog", { name: "Restore a database" })
    await axe(page, "restore database dialog")
    const run = dialog.getByRole("button", { name: "Restore database" })
    await expect(run).toBeDisabled()
    await dialog.getByLabel(`Type ${account}_wp to confirm`).fill(`${account}_wp`)
    await run.click()
    const reauth = page.getByRole("dialog", { name: "Confirm it's you" })
    if (
      await reauth.waitFor({ state: "visible", timeout: 3_000 }).then(
        () => true,
        () => false,
      )
    ) {
      await reauth.getByLabel("Password", { exact: true }).fill(user.password)
      await reauth.getByRole("button", { name: "Confirm" }).click()
    }
    await expect(page.getByText("Database restore started")).toBeVisible()
    await expect(page.getByText("Finished", { exact: true })).toBeVisible({ timeout: 120_000 })
    await expect(page.getByText(/Restored database wp from snapshot/)).toBeVisible()

    // The database as it was before the restore is kept in backups/.
    const list = (await (await page.request.get(`/api/v1/accounts/${id}/files?path=backups`)).json()) as {
      entries: { name: string }[]
    }
    expect(list.entries.some((e) => /^before-restore-wp-\d{8}-\d{6}\.sql\.gz$/.test(e.name))).toBe(true)
  } finally {
    await deleteAccount(page, account, user.password)
  }
})

async function put(page: Page, path: string, data: Record<string, unknown>) {
  const { csrf_token } = (await (await page.request.get("/api/v1/auth/csrf")).json()) as {
    csrf_token: string
  }
  const res = await page.request.put(path, {
    headers: { "X-CSRF-Token": csrf_token, Origin: new URL(page.url()).origin },
    data,
  })
  expect(res.status(), await res.text()).toBe(200)
}

// The same against a real S3-compatible server (the dev container): wrong
// keys are refused, then back up, browse, restore, prune and clean up.
test("backups go to an S3 bucket and come back", async ({ page, user }) => {
  test.setTimeout(300_000)
  const account = `e2bs${Date.now().toString(36)}`.slice(0, 16)
  const { endpoint, secret } = devS3()
  let deleted = false
  const s3 = {
    kind: "s3",
    endpoint,
    bucket: "orbio-e2e",
    prefix: "panel/one",
    region: "us-east-1",
    access_key_id: "orbiopanel-dev",
    insecure_http: true,
  }
  const snapshots = async (id: string) =>
    (
      (await (await page.request.get(`/api/v1/accounts/${id}/backups`)).json()) as {
        snapshots: { snapshot_id: string }[]
      }
    ).snapshots.map((x) => x.snapshot_id)

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    const id = await accountId(page, account)
    await writeFile(page, id, "notes.txt", "first version\n")

    await put(page, "/api/v1/backups/destination", { ...s3, secret_access_key: "not-the-right-secret" })
    await page.goto(`/backups?account=${id}`)
    await page.getByTestId("backup-now").click()
    await expect(
      page.getByText("The bucket could not be reached, or it refused the keys.").first(),
    ).toBeVisible({ timeout: 120_000 })
    expect(await snapshots(id)).toEqual([])
    // A bucket that cannot be reached does not keep an account from being deleted.
    const other = `${account}x`
    await createAccount(page, other)
    // Opening its backups makes its settings, and so its repository password.
    expect(await snapshots(await accountId(page, other))).toEqual([])
    await deleteAccount(page, other, user.password)

    await put(page, "/api/v1/backups/destination", { ...s3, secret_access_key: secret })
    await page.goto(`/backups?account=${id}`)
    await page.getByTestId("backup-now").click()
    await expect.poll(async () => (await snapshots(id)).length, { timeout: 120_000 }).toBe(1)
    const [first = ""] = await snapshots(id)
    expect(devS3Files(`orbio-e2e/panel/one/${account}/snapshots`)).toHaveLength(1)
    await expect(page.getByText("Finished", { exact: true })).toBeVisible({ timeout: 60_000 })
    await writeFile(page, id, "notes.txt", "second version\n", true)

    const row = page.getByRole("row").filter({ hasText: "You" })
    await row.getByTestId("browse-snapshot").click()
    const dialog = page.getByRole("dialog", { name: "Browse snapshot" })
    await expect(dialog.getByRole("listitem").filter({ hasText: "notes.txt" })).toBeVisible({
      timeout: 30_000,
    })
    await dialog.getByRole("button", { name: "Restore notes.txt" }).click()
    await dialog.getByTestId("confirm-restore").click()
    await expect
      .poll(() => readFile(page, id, `restored-${first.slice(0, 8)}/notes.txt`), { timeout: 60_000 })
      .toBe("first version\n")

    // With one snapshot kept, the next one replaces the first.
    await put(page, `/api/v1/accounts/${id}/backups`, {
      enabled: true,
      run_time: "02:00",
      keep_daily: 1,
      keep_weekly: 0,
      keep_monthly: 0,
    })
    await expect(page.getByTestId("backup-now")).toBeEnabled({ timeout: 30_000 })
    await page.getByTestId("backup-now").click()
    await expect
      .poll(
        async () => {
          const ids = await snapshots(id)
          return ids.length === 1 && ids[0] !== first
        },
        { timeout: 120_000 },
      )
      .toBe(true)
    expect(devS3Files(`orbio-e2e/panel/one/${account}/snapshots`)).toHaveLength(1)

    // Deleting the account leaves only the empty repository in the bucket.
    await deleteAccount(page, account, user.password)
    deleted = true
    expect(
      devS3Files(`orbio-e2e/panel/one/${account}`).filter((f) =>
        /\/(snapshots|index|data\/[0-9a-f]{2})\//.test(f),
      ),
    ).toEqual([])
  } finally {
    await put(page, "/api/v1/backups/destination", { kind: "local" })
    if (!deleted) await deleteAccount(page, account, user.password)
  }
})
