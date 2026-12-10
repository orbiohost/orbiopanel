import { randomBytes } from "node:crypto"

import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe, setPanelTheme } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Runs against the real root agent: every change below happens in the
// account's home on disk, as the account's Linux user.

/** Opens the file manager on the account (by id: earlier runs may have left others). */
async function openFiles(page: Page, account: string): Promise<string> {
  const res = await page.request.get("/api/v1/accounts")
  const { items } = (await res.json()) as { items: { id: string; name: string }[] }
  const id = items.find((a) => a.name === account)?.id
  expect(id, `account ${account}`).toBeTruthy()
  await page.goto(`/files?account=${id}`)
  const picker = page.getByRole("combobox", { name: "Hosting account" })
  if (await picker.isVisible()) await expect(picker).toHaveText(account)
  return id ?? ""
}

function row(page: Page, name: string) {
  return page.getByRole("row").filter({ has: page.getByText(name, { exact: true }) })
}

async function rowAction(page: Page, name: string, action: string) {
  await page.getByRole("button", { name: `Actions for ${name}`, exact: true }).click()
  await page.getByRole("menuitem", { name: action, exact: true }).click()
}

async function nameDialog(page: Page, value: string, submit: string) {
  // The dialog with this submit button (the editor is a dialog too).
  const dialog = page
    .getByRole("dialog")
    .filter({ has: page.getByRole("button", { name: submit, exact: true }) })
  await dialog.getByLabel(/name|folder/i).fill(value)
  await dialog.getByRole("button", { name: submit, exact: true }).click()
  await expect(dialog).toBeHidden()
}

test("files are created, edited, uploaded, zipped, trashed and restored", async ({ page, user }) => {
  test.setTimeout(240_000)
  const account = `e2ef${Date.now().toString(36)}`.slice(0, 16)
  const problems: string[] = []
  page.on("console", (m) => {
    // Refused requests (this test makes some on purpose) are logged by the browser.
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) problems.push(m.text())
  })
  page.on("pageerror", (e) => problems.push(e.message))

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await expect(page.getByRole("link", { name: "Files", exact: true })).toBeVisible()
  await createAccount(page, account)
  try {
    const id = await openFiles(page, account)
    await expect(page.getByRole("heading", { name: "Files", level: 1 })).toBeVisible()

    // A folder, and a new file in it opened straight in the editor.
    await page.getByTestId("new-folder").click()
    await nameDialog(page, "public_html", "Create")
    await page.getByRole("link", { name: "public_html" }).click()
    await expect(page.getByRole("navigation", { name: "breadcrumb" })).toContainText("public_html")
    await page.getByTestId("new-file").click()
    await nameDialog(page, "index.php", "Create")
    const editor = page.getByTestId("file-editor")
    await expect(editor).toBeVisible()
    const text = editor.getByLabel("Contents of index.php")
    await text.fill("<?php echo 'hello from the file manager';\n")
    // CodeMirror loaded the PHP grammar: highlighted code is wrapped in spans.
    await expect(text.locator(".cm-line span").first()).toBeVisible()
    await text.press("Control+s")
    await expect(page.getByText("Saved index.php")).toBeVisible()
    // Escape belongs to the editor (Esc, then Tab, leaves it); the sheet stays.
    await text.press("Escape")
    await expect(editor).toBeVisible()
    await editor.getByRole("button", { name: "Close" }).click()
    await expect(editor).toBeHidden()

    // The saved bytes come back through the download endpoint.
    const dl = await page.request.get(
      `/api/v1/accounts/${id}/files/download?path=${encodeURIComponent("public_html/index.php")}`,
    )
    expect(dl.status()).toBe(200)
    expect(dl.headers()["content-disposition"]).toBe("attachment; filename=index.php")
    expect(await dl.text()).toBe("<?php echo 'hello from the file manager';\n")

    // An upload of two chunks (4 MiB + a little), then rename and permissions.
    // Random bytes: a file of one repeated byte would zip ~1000:1, which the
    // agent rightly refuses to unzip later (zip bomb check).
    const big = randomBytes(4 * 1024 * 1024 + 4096)
    await page
      .getByTestId("upload-input")
      .setInputFiles({ name: "big.bin", mimeType: "application/octet-stream", buffer: big })
    await expect(page.getByText("Uploaded big.bin")).toBeVisible({ timeout: 60_000 })
    await expect(row(page, "big.bin")).toContainText("4 MiB")
    await rowAction(page, "big.bin", "Rename")
    await nameDialog(page, "data.bin", "Rename")
    await expect(row(page, "data.bin")).toBeVisible()
    await rowAction(page, "data.bin", "Permissions")
    const chmod = page.getByRole("dialog")
    await chmod.getByLabel("Permissions").fill("600")
    await expect(chmod).toContainText("rw-------")
    await chmod.getByRole("button", { name: "Change" }).click()
    await expect(row(page, "data.bin")).toContainText("600")

    // The panel's own folders cannot be made by hand.
    await page.getByRole("link", { name: "Home" }).click()
    await page.getByTestId("new-folder").click()
    const dialog = page.getByRole("dialog")
    await dialog.getByLabel("Name").fill("tmp")
    await dialog.getByRole("button", { name: "Create" }).click()
    await expect(page.getByText("managed by the panel")).toBeVisible()
    await dialog.getByRole("button", { name: "Cancel" }).click()

    // Zip the folder, then unzip the archive into a new folder.
    await row(page, "public_html").getByRole("checkbox").check()
    await page.getByRole("button", { name: "Compress" }).click()
    await nameDialog(page, "public_html.zip", "Compress")
    await expect(page.getByText("Created public_html.zip with 2 files")).toBeVisible({ timeout: 30_000 })
    await rowAction(page, "public_html.zip", "Extract")
    await nameDialog(page, "unzipped", "Extract")
    await expect(page.getByText("Extracted 2 files into unzipped")).toBeVisible({ timeout: 30_000 })
    const crumbs = page.getByRole("navigation", { name: "breadcrumb" })
    await page.getByRole("link", { name: "unzipped" }).click()
    await expect(crumbs).toContainText("unzipped")
    await page.getByRole("link", { name: "public_html" }).click()
    await expect(crumbs).toContainText(/unzipped.*public_html/)
    await expect(row(page, "index.php")).toBeVisible()
    // Unpacked files get standard permissions (644, or 755 when executable).
    await expect(row(page, "data.bin")).toContainText("644")

    // Trash and restore, then empty the trash.
    await page.getByRole("link", { name: "Home" }).click()
    await rowAction(page, "public_html.zip", "Move to trash")
    await page.getByRole("alertdialog").getByRole("button", { name: "Move to trash" }).click()
    await expect(row(page, "public_html.zip")).toHaveCount(0)
    await page.getByRole("tab", { name: "Trash" }).click()
    await expect(row(page, "public_html.zip")).toBeVisible()
    await page.getByRole("button", { name: "Restore public_html.zip" }).click()
    await expect(page.getByText("Restored to public_html.zip")).toBeVisible()
    await page.getByRole("tab", { name: "Files" }).click()
    await expect(row(page, "public_html.zip")).toBeVisible()
    await rowAction(page, "public_html.zip", "Move to trash")
    await page.getByRole("alertdialog").getByRole("button", { name: "Move to trash" }).click()
    await page.getByRole("tab", { name: "Trash" }).click()
    await page.getByRole("button", { name: "Empty trash" }).click()
    await page.getByRole("alertdialog").getByRole("button", { name: "Empty trash" }).click()
    await expect(page.getByText("The trash is empty")).toBeVisible()

    // The populated page passes the accessibility checks.
    await page.getByRole("tab", { name: "Files" }).click()
    await expect(row(page, "unzipped")).toBeVisible()
    await axe(page, "file list")

    // The code editor with highlighted PHP passes too, in both themes
    // (syntax colours must keep 4.5:1 on the editor's background).
    for (const theme of ["light", "dark"] as const) {
      await setPanelTheme(page, theme)
      await page.getByRole("link", { name: "public_html" }).click()
      await row(page, "index.php").getByRole("button", { name: "index.php", exact: true }).click()
      const ed = page.getByTestId("file-editor")
      await expect(ed.locator(".cm-line span").first()).toBeVisible()
      // Scan once the sheet has finished fading in, not a blend of both.
      await ed.evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)))
      await axe(page, `editor (${theme})`)
      await ed.getByRole("button", { name: "Close" }).click()
      await expect(ed).toBeHidden()
      await page.getByRole("link", { name: "Home" }).click()
    }
    expect(problems).toEqual([])
  } finally {
    // Even after a failure, so a run leaves no account behind.
    await deleteAccount(page, account, user.password)
  }
})
