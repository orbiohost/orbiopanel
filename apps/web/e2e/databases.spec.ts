import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Runs against the real root agent and the dev MariaDB: every change below
// is a real CREATE / GRANT / DROP on the server.

async function openDatabases(page: Page, account: string) {
  const res = await page.request.get("/api/v1/accounts")
  const { items } = (await res.json()) as { items: { id: string; name: string }[] }
  const id = items.find((a) => a.name === account)?.id
  expect(id, `account ${account}`).toBeTruthy()
  await page.goto(`/databases?account=${id}`)
  await expect(page.getByRole("heading", { name: "Databases", level: 1 })).toBeVisible()
}

async function rowAction(page: Page, name: string, action: string) {
  await page.getByRole("button", { name: `Actions for ${name}`, exact: true }).click()
  await page.getByRole("menuitem", { name: action, exact: true }).click()
}

async function createNamed(page: Page, button: string, name: string) {
  await page.getByTestId(button).click()
  const sheet = page.getByRole("dialog")
  await sheet.getByLabel("Name").fill(name)
  await sheet.getByRole("button", { name: "Create", exact: true }).click()
}

/** Writes a file into the account's home through the API, as the file manager does. */
async function writeFile(page: Page, account: string, path: string, content: string) {
  const { items } = (await (await page.request.get("/api/v1/accounts")).json()) as {
    items: { id: string; name: string }[]
  }
  const id = items.find((a) => a.name === account)?.id ?? ""
  const { csrf_token } = (await (await page.request.get("/api/v1/auth/csrf")).json()) as {
    csrf_token: string
  }
  const origin = new URL(page.url()).origin
  const res = await page.request.put(`/api/v1/accounts/${id}/files/content`, {
    headers: { "X-CSRF-Token": csrf_token, Origin: origin },
    data: { path, content, create: true },
  })
  expect(res.status(), await res.text()).toBe(200)
}

/** Reads the one-time password dialog and closes it. */
async function takePassword(page: Page, user: string): Promise<string> {
  const dialog = page.getByRole("dialog", { name: "Save this password" })
  await expect(dialog).toBeVisible()
  await expect(dialog).toContainText(user)
  const password = (await dialog.getByTestId("db-password").textContent()) ?? ""
  expect(password).toMatch(/^[A-Z2-7]{26}$/)
  return password
}

test("databases and users are created, granted, reset and dropped", async ({ page, user }) => {
  test.setTimeout(180_000)
  const account = `e2ed${Date.now().toString(36)}`.slice(0, 16)
  const problems: string[] = []
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) problems.push(m.text())
  })
  page.on("pageerror", (e) => problems.push(e.message))

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    await openDatabases(page, account)
    await expect(page.getByText("No databases yet")).toBeVisible()

    // The full name is shown while typing; a bad name is refused in the form.
    await page.getByTestId("new-database").click()
    const sheet = page.getByRole("dialog")
    await sheet.getByLabel("Name").fill("Bad-Name")
    await sheet.getByRole("button", { name: "Create", exact: true }).click()
    await expect(sheet.getByText(/lower-case letters, digits and _/i).first()).toBeVisible()
    await sheet.getByLabel("Name").fill("wp")
    await expect(sheet).toContainText(`Full name: ${account}_wp`)
    await sheet.getByRole("button", { name: "Create", exact: true }).click()
    await expect(page.getByText(`Created ${account}_wp`)).toBeVisible()
    await expect(page.getByRole("cell", { name: `${account}_wp`, exact: true })).toBeVisible()

    // A second database with the same name is refused by the server.
    await createNamed(page, "new-database", "wp")
    await expect(page.getByText("A database with this name already exists.")).toBeVisible()
    await page.keyboard.press("Escape")

    // A user, with its password shown once.
    await createNamed(page, "new-db-user", "app")
    const first = await takePassword(page, `${account}_app`)
    await axe(page, "database password dialog")
    await page.getByRole("button", { name: "Done" }).click()
    await expect(page.getByRole("cell", { name: `${account}_app`, exact: true })).toBeVisible()

    // Full access, then read only.
    for (const [choice, shown] of [
      ["Full access", "Full access"],
      ["Read only", "Read only"],
    ] as const) {
      await rowAction(page, `${account}_wp`, "Manage access")
      const access = page.getByRole("dialog", { name: `Access to ${account}_wp` })
      await access.getByRole("combobox", { name: `${account}_app` }).click()
      await page.getByRole("option", { name: choice, exact: true }).click()
      await access.getByRole("button", { name: "Save" }).click()
      await expect(page.getByText(`Access to ${account}_wp saved`).first()).toBeVisible()
      await expect(page.getByText(`${account}_app · ${shown}`)).toBeVisible()
    }
    // The user's row shows the same access from its side.
    await expect(page.getByText(`${account}_wp · Read only`)).toBeVisible()

    for (const theme of ["light", "dark"] as const) {
      await setPanelTheme(page, theme)
      await axe(page, `databases (${theme})`)
    }

    // A new password, different from the first.
    await rowAction(page, `${account}_app`, "Reset password")
    await page.getByRole("alertdialog").getByRole("button", { name: "Reset password" }).click()
    const second = await takePassword(page, `${account}_app`)
    expect(second).not.toBe(first)
    await page.getByRole("button", { name: "Done" }).click()

    // Export: a job writes a dated .sql.gz into the account's files.
    await rowAction(page, `${account}_wp`, "Export")
    const job = page.getByRole("dialog", { name: `Exporting ${account}_wp` })
    await expect(job).toContainText(/backups\/databases\/.+\.sql\.gz/)
    await expect(job.getByText("Succeeded")).toBeVisible({ timeout: 60_000 })
    const exported = ((await job.getByText(/^backups\/databases\//).textContent()) ?? "").trim()
    await axe(page, "database export job")
    await job.getByRole("button", { name: "Close" }).last().click()

    // Import that file back.
    await rowAction(page, `${account}_wp`, "Import…")
    const importSheet = page.getByRole("dialog", { name: `Import into ${account}_wp` })
    await importSheet.getByLabel("File").fill(exported)
    await importSheet.getByRole("button", { name: "Start import" }).click()
    const importing = page.getByRole("dialog", { name: `Importing into ${account}_wp` })
    await expect(importing.getByText("Succeeded")).toBeVisible({ timeout: 60_000 })
    await importing.getByRole("button", { name: "Close" }).last().click()

    // A file with an SQL error fails, and the job log says where.
    await writeFile(page, account, "bad.sql", "CREATE TABLE ok (a int);\nSELECT nope FROM nowhere;\n")
    await rowAction(page, `${account}_wp`, "Import…")
    await page
      .getByRole("dialog", { name: `Import into ${account}_wp` })
      .getByLabel("File")
      .fill("bad.sql")
    await page.getByRole("button", { name: "Start import" }).click()
    const failing = page.getByRole("dialog", { name: `Importing into ${account}_wp` })
    await expect(failing.getByText("Failed", { exact: true })).toBeVisible({ timeout: 60_000 })
    await expect(failing).toContainText(/ERROR 1146 .* at line 2/)
    await failing.getByRole("button", { name: "Close" }).last().click()

    // Dropping a database needs its name typed.
    await rowAction(page, `${account}_wp`, "Drop database")
    const confirm = page.getByRole("alertdialog")
    await expect(confirm.getByRole("button", { name: "Drop database" })).toBeDisabled()
    await confirm.getByRole("textbox").fill(`${account}_wp`)
    await confirm.getByRole("button", { name: "Drop database" }).click()
    await expect(page.getByText(`Dropped ${account}_wp`)).toBeVisible()
    await expect(page.getByText("No databases yet")).toBeVisible()
    // The grant went with it.
    await expect(page.getByRole("row", { name: new RegExp(`${account}_app`) })).toContainText("None")

    await rowAction(page, `${account}_app`, "Drop user")
    await page.getByRole("alertdialog").getByRole("button", { name: "Drop user" }).click()
    await expect(page.getByText(`Dropped ${account}_app`)).toBeVisible()
    await expect(page.getByText("No database users yet")).toBeVisible()

    // Deleting the account drops what is left (a database and a user here).
    await createNamed(page, "new-database", "left")
    await expect(page.getByText(`Created ${account}_left`)).toBeVisible()
    await createNamed(page, "new-db-user", "left")
    await takePassword(page, `${account}_left`)
    await page.getByRole("button", { name: "Done" }).click()

    expect(problems).toEqual([])
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
