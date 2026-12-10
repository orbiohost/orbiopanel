import { Resolver } from "node:dns/promises"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 3 step 1: a zone added in the panel is served by the dev PowerDNS
// on 127.0.0.1:8054, and record changes reach it.
const dns = new Resolver({ timeout: 2_000, tries: 1 })
dns.setServers(["127.0.0.1:8054"])

async function answers(fn: () => Promise<string[]>): Promise<string[]> {
  return fn().catch(() => [])
}

test("a DNS zone is served and its records can be changed", async ({ page, user }) => {
  test.setTimeout(180_000)
  const account = `e2dn${Date.now().toString(36)}`.slice(0, 16)
  const zone = `${account}.example`

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    await page.goto("/dns")
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    const add = page.getByTestId("add-zone")
    await expect(add).toBeEnabled()
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await expect(page.getByTestId("nameserver").first()).toHaveText("ns1.orbiopanel.test")
    await add.click()
    const dialog = page.getByRole("dialog", { name: "Add zone" })
    await dialog.getByLabel("Domain", { exact: true }).fill(zone)
    await dialog.getByRole("button", { name: "Add zone" }).click()
    await expect(page.getByText("Zone added")).toBeVisible()
    await expect(page.getByTestId("zone-name")).toHaveText(zone)

    // The defaults point the zone and www at this server (127.0.0.1 in dev).
    await expect.poll(() => answers(() => dns.resolve4(zone)), { timeout: 30_000 }).toEqual(["127.0.0.1"])
    expect(await dns.resolve4(`www.${zone}`)).toEqual(["127.0.0.1"])
    expect((await dns.resolveNs(zone)).sort()).toEqual(["ns1.orbiopanel.test", "ns2.orbiopanel.test"])

    // A TXT record and an MX record.
    const addRecord = async (type: string, name: string, content: string) => {
      await page.getByTestId("add-record").click()
      const sheet = page.getByRole("dialog", { name: "Add record" })
      await sheet.getByTestId("record-type").click()
      await page.getByRole("option", { name: type, exact: true }).click()
      await sheet.getByLabel("Name", { exact: true }).fill(name)
      await sheet.getByLabel("Value", { exact: true }).fill(content)
      await sheet.getByRole("button", { name: "Add record" }).click()
      await expect(page.getByText("Record added")).toBeVisible()
      await expect(sheet).toBeHidden()
    }
    await addRecord("TXT", "_dmarc", "v=DMARC1; p=none")
    await addRecord("MX", "@", "mail")
    await expect
      .poll(
        async () =>
          await answers(async () => (await dns.resolveTxt(`_dmarc.${zone}`)).map((r) => r.join(""))),
      )
      .toEqual(["v=DMARC1; p=none"])
    expect(await dns.resolveMx(zone)).toMatchObject([{ exchange: `mail.${zone}`, priority: 10 }])

    // A bad value is refused with the API's message.
    await page.getByTestId("add-record").click()
    const sheet = page.getByRole("dialog", { name: "Add record" })
    await sheet.getByLabel("Name", { exact: true }).fill("@")
    await sheet.getByLabel("Value", { exact: true }).fill("2001:db8::1")
    await sheet.getByRole("button", { name: "Add record" }).click()
    await expect(page.getByText("That value is not valid for this record type.")).toBeVisible()
    await page.keyboard.press("Escape")
    await axe(page, "dns zone")

    // Deleting the www record and then the zone.
    const www = page.getByRole("row").filter({ hasText: "www" }).filter({ hasText: "A" }).first()
    await www.getByRole("button", { name: /^Actions for www/ }).click()
    await page.getByRole("menuitem", { name: "Delete record" }).click()
    await page.getByRole("alertdialog").getByRole("button", { name: "Delete record" }).click()
    await expect(page.getByText("Record deleted")).toBeVisible()
    await expect.poll(() => answers(() => dns.resolve4(`www.${zone}`))).toEqual([])

    await page.getByRole("button", { name: "All zones" }).click()
    await page.getByRole("button", { name: `Actions for ${zone}` }).click()
    await page.getByRole("menuitem", { name: "Delete zone" }).click()
    const confirm = page.getByRole("alertdialog")
    await confirm.getByRole("textbox").fill(zone)
    await confirm.getByRole("button", { name: "Delete zone" }).click()
    await expect(page.getByText("Zone deleted")).toBeVisible()
    await expect.poll(() => answers(() => dns.resolve4(zone))).toEqual([])
  } finally {
    await deleteAccount(page, account, user.password)
  }
})
