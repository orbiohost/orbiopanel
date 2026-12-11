import { execFileSync } from "node:child_process"
import { createHmac } from "node:crypto"

import { request as pwRequest } from "@playwright/test"

import { createAccount, deleteAccount } from "./support/accounts"
import { fetchEdge } from "./support/apps"
import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 2b step 8: repository access. A deploy key for SSH URLs, and a
// GitHub-style signed push that deploys the app. A real private clone is
// not tested here: the agent refuses private Git hosts, and the tests have
// no private repository on a public one.
const REPO = "https://github.com/heroku/node-js-getting-started.git"
const BRANCH = "main"

test("a signed push deploys the app; SSH URLs need the deploy key", async ({ page, user, baseURL }) => {
  test.setTimeout(900_000)
  const account = `e2ew${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}-app.example.test`
  const head =
    execFileSync("git", ["ls-remote", REPO, `refs/heads/${BRANCH}`])
      .toString()
      .split("\t")[0] ?? ""
  expect(head).toMatch(/^[0-9a-f]{40}$/)

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  const hooks = await pwRequest.newContext({ baseURL })
  try {
    await page.goto("/apps")
    const picker = page.getByRole("combobox", { name: "Hosting account" })
    const newApp = page.getByTestId("new-app")
    await expect(newApp).toBeEnabled()
    if (await picker.isVisible()) {
      await picker.click()
      await page.getByRole("option", { name: account, exact: true }).click()
    }
    await newApp.click()
    const sheet = page.getByRole("dialog", { name: "New app" })
    await sheet.getByLabel("Name", { exact: true }).fill("hooked")
    await sheet.getByLabel("Repository URL").fill(REPO)
    await sheet.getByRole("button", { name: "Add app" }).click()
    await expect(page.getByText("App added")).toBeVisible()
    await page.getByRole("link", { name: "hooked", exact: true }).click()
    await expect(page.getByRole("heading", { name: "hooked", level: 1 })).toBeVisible()

    await page.getByTestId("add-app-domain").click()
    const add = page.getByRole("dialog", { name: "Add domain" })
    await add.getByLabel("Domain", { exact: true }).fill(domain)
    await add.getByRole("button", { name: "Add domain" }).click()
    await expect(page.getByRole("row").filter({ hasText: domain })).toBeVisible({ timeout: 60_000 })

    // Deploy on push: the secret is shown once.
    await expect(page.getByRole("heading", { name: "Repository access" })).toBeVisible()
    await page.getByTestId("create-webhook").click()
    const dialog = page.getByRole("alertdialog", { name: "Webhook secret" })
    const secret = (await dialog.getByTestId("webhook-secret").textContent()) ?? ""
    expect(secret).toMatch(/^[A-Za-z0-9_-]{43}$/)
    await dialog.getByRole("button", { name: "I have copied it" }).click()
    const hookURL = (await page.getByTestId("webhook-url").textContent()) ?? ""
    const path = new URL(hookURL).pathname
    expect(path).toMatch(/^\/api\/v1\/hooks\/apps\/[0-9a-f-]{36}$/)
    await expect(page.getByTestId("webhook-secret")).toHaveCount(0)

    const send = (event: string, payload: object, key = secret) => {
      const body = JSON.stringify(payload)
      return hooks.post(path, {
        data: body,
        headers: {
          "Content-Type": "application/json",
          "X-GitHub-Event": event,
          "X-Hub-Signature-256": `sha256=${createHmac("sha256", key).update(body).digest("hex")}`,
        },
      })
    }
    const push = { ref: `refs/heads/${BRANCH}`, after: head }
    expect((await send("push", push, "not-the-secret")).status()).toBe(401)
    expect(await (await send("ping", { zen: "hi" })).json()).toMatchObject({ result: "pong" })
    expect(await (await send("push", { ...push, ref: "refs/heads/other" })).json()).toMatchObject({
      result: "ignored",
      reason: "other_branch",
    })
    const res = await send("push", push)
    expect(res.status()).toBe(202)
    expect(await res.json()).toMatchObject({ result: "deploying", commit: head })

    await expect(page.getByText(/is live: release 1/)).toBeVisible({ timeout: 600_000 })
    await expect(page.getByText(new RegExp(`^Live: release 1, ${head.slice(0, 7)} `))).toBeVisible()
    const served = await fetchEdge(domain, (a) => a.status === 200)
    expect(served.body).toContain("Getting Started")

    // A deploy key: the public half is shown, with its fingerprint.
    await page.getByTestId("create-deploy-key").click()
    await expect(page.getByText("Deploy key created. Add it to the repository.")).toBeVisible()
    await expect(page.getByTestId("deploy-key-public")).toHaveText(/^ssh-ed25519 [A-Za-z0-9+/]+=* /)
    await expect(page.getByText(/^Fingerprint SHA256:/)).toBeVisible()
    await axe(page, "app repository access")

    // Without the key, an SSH URL cannot deploy, and the card says so.
    await page.getByRole("button", { name: "Remove key" }).click()
    const confirm = page.getByRole("alertdialog", { name: "Remove the deploy key?" })
    await confirm.getByRole("button", { name: "Remove key" }).click()
    await expect(page.getByText("Deploy key removed")).toBeVisible()
    const appURL = page.url()
    await page.goto("/apps")
    await page.getByRole("button", { name: "Actions for hooked" }).click()
    await page.getByRole("menuitem", { name: "Edit" }).click()
    const edit = page.getByRole("dialog", { name: "Edit hooked" })
    await edit.getByLabel("Repository URL").fill("git@github.com:heroku/node-js-getting-started.git")
    await edit.getByRole("button", { name: "Save" }).click()
    await expect(edit).toBeHidden()
    await page.goto(appURL)
    await expect(page.getByText("This repository needs the deploy key")).toBeVisible()
    expect((await send("push", push)).status()).toBe(409)

    // Turning the webhook off refuses later pushes.
    await page.getByRole("button", { name: "Turn off" }).click()
    await page.getByRole("alertdialog").getByRole("button", { name: "Turn off" }).click()
    await expect(page.getByText("Deploy on push turned off")).toBeVisible()
    expect((await send("push", push)).status()).toBe(404)
  } finally {
    await hooks.dispose()
    await deleteAccount(page, account, user.password)
  }
})
