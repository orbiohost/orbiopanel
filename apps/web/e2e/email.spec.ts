import { Resolver } from "node:dns/promises"

import type { Page } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"
import {
  inbox,
  MAIL_HOST,
  rcptReply,
  sendMail,
  subscribedFolders,
  throughCaddy,
  webmailUsers,
} from "./support/mail"

// Phase 4: a mail domain made in the panel works on the dev mail server:
// its mailboxes sign in, send and receive, and stop when they are told to.
const dns = new Resolver({ timeout: 2_000, tries: 1 })
dns.setServers(["127.0.0.1:8054"])

async function pickAccount(page: Page, account: string) {
  const picker = page.getByRole("combobox", { name: "Hosting account" })
  if (await picker.isVisible()) {
    await picker.click()
    await page.getByRole("option", { name: account, exact: true }).click()
  }
}

async function addMailbox(page: Page, local: string, password: string) {
  await page.getByTestId("add-mailbox").click()
  const sheet = page.getByRole("dialog", { name: "Add mailbox" })
  await sheet.getByLabel("Name", { exact: true }).fill(local)
  await sheet.getByLabel("Password", { exact: true }).fill(password)
  await sheet.getByRole("button", { name: "Add mailbox" }).click()
  await expect(sheet).toBeHidden()
}

test("a mail domain sends and receives mail", async ({ page, user }) => {
  test.setTimeout(300_000)
  const account = `e2ml${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}.example`
  const ann = `ann@${domain}`
  const bob = `bob@${domain}`
  const password = `mail ${account} "quoted" pass`

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  try {
    // The domain's zone is here, so its mail records can be added.
    await page.goto("/dns")
    await expect(page.getByTestId("add-zone")).toBeEnabled()
    await pickAccount(page, account)
    await page.getByTestId("add-zone").click()
    const zone = page.getByRole("dialog", { name: "Add zone" })
    await zone.getByLabel("Domain", { exact: true }).fill(domain)
    await zone.getByRole("button", { name: "Add zone" }).click()
    await expect(page.getByTestId("zone-name")).toHaveText(domain)

    await page.goto("/email")
    await expect(page.getByTestId("add-mail-domain")).toBeEnabled()
    await pickAccount(page, account)
    await page.getByTestId("add-mail-domain").click()
    const add = page.getByRole("dialog", { name: "Add mail domain" })
    await add.getByLabel("Domain", { exact: true }).fill(domain)
    await add.getByRole("button", { name: "Add mail domain" }).click()
    await expect(page.getByTestId("mail-domain-name")).toHaveText(domain)
    // An administrator's domain needs no proof.
    await expect(page.getByTestId("verify-card")).toHaveCount(0)
    await expect
      .poll(() => dns.resolveMx(domain).catch(() => []), { timeout: 30_000 })
      .toMatchObject([{ exchange: MAIL_HOST, priority: 10 }])
    const dkim = (await dns.resolveTxt(`orbio._domainkey.${domain}`)).map((r) => r.join(""))
    expect(dkim[0]).toMatch(/^v=DKIM1; k=rsa; p=MII/)
    await expect(page.getByTestId("dns-dkim")).toContainText(dkim.join(""))

    await addMailbox(page, "ann", password)
    await addMailbox(page, "bob", password)
    await page.getByTestId("add-alias").click()
    const alias = page.getByRole("dialog", { name: "Add alias" })
    await alias.getByLabel("Name", { exact: true }).fill("info")
    await alias.getByLabel("Send to").fill("not an address")
    await alias.getByRole("button", { name: "Add alias" }).click()
    await expect(alias.getByText("Enter full email addresses, one per line.")).toBeVisible()
    await alias.getByLabel("Send to").fill(ann)
    await alias.getByRole("button", { name: "Add alias" }).click()
    await expect(page.getByText("Alias added")).toBeVisible()
    await expect(alias).toBeHidden()
    await axe(page, "mail domain")

    // Bob writes to the alias; Ann reads it, signed with the domain's key.
    const subject = `Hello ${account}`
    expect(await sendMail({ user: bob, password, to: `info@${domain}`, subject })).toMatch(/^250 /)
    await expect.poll(() => inbox(ann, password), { timeout: 30_000 }).toContain(`Subject: ${subject}`)
    expect(await inbox(ann, password)).toMatch(new RegExp(`DKIM-Signature:[^]*d=${domain}`))
    // Not under someone else's name, and not with a wrong password.
    expect(await sendMail({ user: bob, password, from: ann, to: ann, subject })).toMatch(/^553 /)
    expect(await inbox(ann, "a wrong password")).toBeNull()

    // Webmail: Ann reads the message and answers Bob.
    const [webmail] = await Promise.all([
      page.waitForEvent("popup"),
      page.getByRole("link", { name: "Open webmail" }).click(),
    ])
    await webmail.locator("#rcmloginuser").fill(ann)
    await webmail.locator("#rcmloginpwd").fill("a wrong password")
    await webmail.locator("#rcmloginsubmit").click()
    await expect(webmail.getByText("Login failed.")).toBeVisible({ timeout: 30_000 })
    await webmail.locator("#rcmloginuser").fill(ann)
    await webmail.locator("#rcmloginpwd").fill(password)
    await webmail.locator("#rcmloginsubmit").click()
    await expect(webmail.locator("#messagelist")).toContainText(subject, { timeout: 30_000 })
    await webmail.goto(new URL("/?_task=mail&_action=compose", webmail.url()).href)
    await webmail.locator("#compose_to input").fill(`${bob},`)
    await webmail.locator("#compose-subject").fill(`Re: ${subject}`)
    await webmail.locator("#composebody").fill("Sent from the webmail.")
    await expect(webmail.getByText("Maximum allowed file size is 35 MB")).toBeVisible()
    await webmail.locator(".btn.send:visible").click({ timeout: 10_000 })
    await expect.poll(() => inbox(bob, password), { timeout: 30_000 }).toContain(`Subject: Re: ${subject}`)
    expect(webmailUsers(domain)).toBe(1)
    await webmail.close()
    // The same, as the world sees it: behind Caddy, over HTTPS.
    const front = await throughCaddy(MAIL_HOST)
    expect(front.status).toBe(200)
    expect(front.body).toContain("rcmloginuser")
    expect(front.cookies.join()).toMatch(/roundcube_sessid=.*; secure; HttpOnly/i)

    // A backup has the mail; restoring puts it in a folder of its own and
    // leaves the inbox alone.
    const mailPage = page.url()
    await page.goto(`/backups?account=${new URL(mailPage).searchParams.get("account") ?? ""}`)
    await page.getByRole("button", { name: "Back up now" }).click()
    await expect(page.getByTestId("job-status")).toHaveAttribute("data-status", "succeeded", {
      timeout: 60_000,
    })
    await page.goto(mailPage)
    await page.getByRole("button", { name: `Actions for ${ann}` }).click()
    await page.getByRole("menuitem", { name: "Restore from backup" }).click()
    const restore = page.getByRole("dialog", { name: "Restore mail from a backup" })
    await restore.getByRole("button", { name: "Restore", exact: true }).click()
    await expect(page.getByTestId("job-status")).toHaveAttribute("data-status", "succeeded", {
      timeout: 60_000,
    })
    // Bob's message, and the copy of Ann's answer in her Sent folder.
    await expect(page.getByRole("log", { name: "Job log" })).toContainText("Restored 2 message(s)")
    const folder = /Restored-[0-9a-f]{8}/.exec(await subscribedFolders(ann, password))?.[0]
    expect(folder).toBeTruthy()
    expect(await inbox(ann, password, folder)).toContain(`Subject: ${subject}`)
    expect((await inbox(ann, password))?.match(/^Subject:/gm)).toHaveLength(1)

    // Turning sign-in off: mail still arrives, Bob cannot read or send.
    await page.getByRole("button", { name: `Actions for ${bob}` }).click()
    await page.getByRole("menuitem", { name: "Edit" }).click()
    const edit = page.getByRole("dialog", { name: "Edit mailbox" })
    await edit.getByLabel("Allow sign-in and sending").click()
    await edit.getByRole("button", { name: "Save" }).click()
    await expect(page.getByText("Sign-in off")).toBeVisible()
    expect(await inbox(bob, password)).toBeNull()
    // 535, or 454 when Dovecot slows this address down after the wrong
    // passwords above for longer than Postfix waits. Never signed in.
    expect(await sendMail({ user: bob, password, to: ann, subject })).toMatch(/^(535|454) /)
    expect(await rcptReply(bob)).toMatch(/^250 /)
    expect(await rcptReply(`nobody@${domain}`)).toMatch(/^550 /)

    // Deleting the domain removes the mailboxes, their mail and the records.
    await page.getByRole("button", { name: "All mail domains" }).click()
    await page.getByRole("button", { name: `Actions for ${domain}` }).click()
    await page.getByRole("menuitem", { name: "Delete mail domain" }).click()
    const confirm = page.getByRole("alertdialog")
    await confirm.getByRole("textbox").fill(domain)
    await confirm.getByRole("button", { name: "Delete mail domain" }).click()
    await expect(page.getByText("Mail domain deleted")).toBeVisible({ timeout: 30_000 })
    expect(await inbox(ann, password)).toBeNull()
    // Nor does the webmail keep Ann's contacts for whoever is ann@ next.
    expect(webmailUsers(domain)).toBe(0)
    expect(await rcptReply(ann)).toMatch(/^55\d /)
    await expect.poll(() => dns.resolveMx(domain).catch(() => [])).toEqual([])
  } finally {
    await deleteAccount(page, account, user.password)
  }
})
