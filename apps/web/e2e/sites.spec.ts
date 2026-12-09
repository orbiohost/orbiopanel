import { execFileSync } from "node:child_process"
import fs from "node:fs"
import http from "node:http"
import https from "node:https"
import os from "node:os"
import path from "node:path"
import { TLSSocket } from "node:tls"

import type { Page } from "@playwright/test"

import { expect, signIn, test } from "./support/fixtures"

// Runs against the real root agent, Docker and Caddy: the site is served by
// the account's OpenLiteSpeed container, which the first test asks directly;
// the HTTPS test goes through the dev Caddy (sites on 127.0.0.1:8443 by SNI,
// plain HTTP on 127.0.0.1:8480) with certificates from the dev Pebble CA.
// Redirects keep the non-standard HTTPS port.
const EDGE_HTTPS = 8443
const EDGE_HTTP = 8480

type EdgeAnswer = { status: number; body: string; location?: string; names?: string; issuer?: string }

/** GET / through the dev Caddy, as a browser asking for host would. */
function fetchEdgeOnce(host: string, secure: boolean): Promise<EdgeAnswer> {
  return new Promise((resolve, reject) => {
    const opts = {
      host: "127.0.0.1",
      port: secure ? EDGE_HTTPS : EDGE_HTTP,
      path: "/",
      headers: { Host: host },
      timeout: 10_000,
      agent: false as const,
    }
    const onRes = (res: http.IncomingMessage) => {
      let body = ""
      const peer = res.socket instanceof TLSSocket ? res.socket.getPeerCertificate() : undefined
      const cn = peer?.issuer.CN
      res.on("data", (c: Buffer) => (body += c.toString()))
      res.on("end", () =>
        resolve({
          status: res.statusCode ?? 0,
          body,
          location: res.headers.location,
          names: peer?.subjectaltname,
          issuer: Array.isArray(cn) ? cn.join(", ") : cn,
        }),
      )
    }
    // The Pebble CA is regenerated on every start, so the chain is checked
    // by name (issuer) rather than trusted.
    const req = secure
      ? https.get({ ...opts, servername: host, rejectUnauthorized: false }, onRes)
      : http.get(opts, onRes)
    req.on("error", reject)
    req.on("timeout", () => req.destroy(new Error("timeout")))
  })
}

/** Retries until check passes: certificates and config reloads take a moment. */
async function fetchEdge(
  host: string,
  secure: boolean,
  check: (a: EdgeAnswer) => boolean,
): Promise<EdgeAnswer> {
  const until = Date.now() + 90_000
  let last: EdgeAnswer | Error
  for (;;) {
    try {
      last = await fetchEdgeOnce(host, secure)
      if (check(last)) return last
    } catch (err) {
      last = err as Error
    }
    if (Date.now() > until)
      throw new Error(`${host}: ${last instanceof Error ? last.message : JSON.stringify(last)}`)
    await new Promise((r) => setTimeout(r, 1_000))
  }
}

/** A self-signed certificate and key for host, made with openssl. */
function selfSigned(host: string): { cert: string; key: string } {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "orbio-cert-"))
  try {
    const certPath = path.join(dir, "cert.pem")
    const keyPath = path.join(dir, "key.pem")
    execFileSync(
      "openssl",
      [
        "req",
        "-x509",
        "-newkey",
        "ec",
        "-pkeyopt",
        "ec_paramgen_curve:P-256",
        "-nodes",
        "-subj",
        `/CN=${host}`,
        "-addext",
        `subjectAltName=DNS:${host}`,
        "-days",
        "30",
        "-keyout",
        keyPath,
        "-out",
        certPath,
      ],
      { stdio: "ignore" },
    )
    return { cert: fs.readFileSync(certPath, "utf8"), key: fs.readFileSync(keyPath, "utf8") }
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
}

/**
 * GET / from the account's container with the given Host header. A job ends
 * when the container is running; the web server inside may need a few more
 * seconds before it answers, so connection errors are retried.
 */
async function fetchFromContainer(account: string, host: string): Promise<{ status: number; body: string }> {
  const until = Date.now() + 30_000
  for (;;) {
    try {
      return await fetchOnce(account, host)
    } catch (err) {
      if (Date.now() > until) throw err
      await new Promise((r) => setTimeout(r, 500))
    }
  }
}

function fetchOnce(account: string, host: string): Promise<{ status: number; body: string }> {
  const out = execFileSync("docker", ["port", `orbio-${account}`, "8080/tcp"], { encoding: "utf8" })
  const port = Number(/127\.0\.0\.1:(\d+)/.exec(out)?.[1])
  if (!port) throw new Error(`no published port for orbio-${account}: ${out}`)
  return new Promise((resolve, reject) => {
    const req = http.get(
      { host: "127.0.0.1", port, path: "/", headers: { Host: host }, timeout: 10_000 },
      (res) => {
        let body = ""
        res.on("data", (c: Buffer) => (body += c.toString()))
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body }))
      },
    )
    req.on("error", reject)
    req.on("timeout", () => req.destroy(new Error("timeout")))
  })
}

/**
 * Runs action, takes the job id from the API answer it causes and waits until
 * that job has succeeded in the page's live job view.
 */
async function untilJobDone(page: Page, method: string, path: RegExp, action: () => Promise<void>) {
  const answered = page.waitForResponse(
    (r) => r.request().method() === method && path.test(new URL(r.url()).pathname),
  )
  await action()
  const res = await answered
  expect(res.status()).toBe(202)
  const { job } = (await res.json()) as { job: { id: string } }
  await expect(page.locator(`[data-testid="job-status"][data-job-id="${job.id}"]`)).toHaveAttribute(
    "data-status",
    "succeeded",
    { timeout: 90_000 },
  )
}

async function createAccount(page: Page, name: string) {
  await page.goto("/settings/hosting-accounts")
  await page.getByTestId("new-account").click()
  await page.getByLabel("Account name").fill(name)
  await page.getByRole("button", { name: "Create account" }).click()
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await expect(row.getByText("Active", { exact: true })).toBeVisible({ timeout: 60_000 })
}

async function deleteAccount(page: Page, name: string, password: string) {
  await page.goto("/settings/hosting-accounts")
  const row = page.getByRole("row", { name: new RegExp(`\\b${name}\\b`) })
  await row.getByRole("button", { name: `Actions for ${name}` }).click()
  await page.getByRole("menuitem", { name: "Delete" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(name)
  await confirm.getByRole("button", { name: "Delete" }).click()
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
  await expect(row).toHaveCount(0, { timeout: 60_000 })
}

test("a site is created, served, changed and deleted", async ({ page, user }) => {
  test.setTimeout(240_000)
  const account = `e2es${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}.example.com`

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  // Sites works now: no "Soon" badge next to it.
  await expect(page.getByRole("link", { name: "Sites", exact: true })).toBeVisible()
  await createAccount(page, account)

  // Create the site (www. is on by default). The form sends the user to the
  // new site's page, which shows the job.
  await page.goto("/sites")
  await page.getByTestId("new-site").click()
  // The account picker only appears when the user has more than one account
  // (for example one left behind by an earlier, interrupted run).
  const picker = page.getByRole("combobox", { name: "Hosting account" })
  if (await picker.isVisible()) {
    await picker.click()
    await page.getByRole("option", { name: account, exact: true }).click()
  }
  await page.getByLabel("Domain").fill(domain)
  await expect(page.getByLabel(`Also serve www.${domain}`)).toBeChecked()
  await untilJobDone(page, "POST", /\/api\/v1\/accounts\/[^/]+\/sites$/, () =>
    page.getByRole("button", { name: "Add site" }).last().click(),
  )
  await expect(page).toHaveURL(/\/sites\/[0-9a-f-]{36}\?job=/)
  await expect(page.getByRole("heading", { name: domain, level: 1 })).toBeVisible()
  const log = page.getByRole("log", { name: "Job log" })
  await expect(log).toContainText("1 site(s)")
  await expect(page.getByText("Active", { exact: true })).toBeVisible({ timeout: 30_000 })
  const domains = page.getByRole("table", { name: "Domains" })
  await expect(domains).toContainText(`www.${domain}`)

  // The account's web server answers for both names with the starter page.
  for (const host of [domain, `www.${domain}`]) {
    const res = await fetchFromContainer(account, host)
    expect(res.status).toBe(200)
    expect(res.body).toContain("This site is ready")
  }

  // Add a domain.
  await page.getByTestId("add-domain").click()
  const addSheet = page.getByRole("dialog", { name: "Add a domain" })
  await addSheet.getByRole("textbox", { name: "Domain" }).fill(`shop.${domain}`)
  await untilJobDone(page, "POST", /\/api\/v1\/sites\/[^/]+\/domains$/, () =>
    addSheet.getByRole("button", { name: "Add domain" }).click(),
  )
  await expect(domains).toContainText(`shop.${domain}`)
  expect((await fetchFromContainer(account, `shop.${domain}`)).body).toContain("This site is ready")

  // Switch to a static site.
  await page.getByLabel("PHP version").click()
  await page.getByRole("option", { name: "Static files only (no PHP)" }).click()
  await untilJobDone(page, "PATCH", /\/api\/v1\/sites\/[^/]+$/, () =>
    page.getByRole("button", { name: "Save changes" }).click(),
  )
  await expect(page.getByText("Static", { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText("Active", { exact: true })).toBeVisible({ timeout: 30_000 })

  // Delete: type the domain; back to the list, which no longer has it.
  await page.getByRole("button", { name: "Delete site" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(domain)
  await confirm.getByRole("button", { name: "Delete site" }).click()
  await expect(page).toHaveURL(/\/sites$/, { timeout: 60_000 })
  await expect(page.getByRole("link", { name: domain })).toHaveCount(0)

  await deleteAccount(page, account, user.password)
})

test("a site is served over HTTPS with automatic and uploaded certificates", async ({ page, user }) => {
  test.setTimeout(420_000)
  const account = `e2eh${Date.now().toString(36)}`.slice(0, 16)
  const domain = `${account}.example.com`
  const www = `www.${domain}`
  const shop = `shop.${domain}`

  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  await page.goto("/sites")
  await page.getByTestId("new-site").click()
  const picker = page.getByRole("combobox", { name: "Hosting account" })
  if (await picker.isVisible()) {
    await picker.click()
    await page.getByRole("option", { name: account, exact: true }).click()
  }
  await page.getByLabel("Domain").fill(domain)
  await page.getByLabel("PHP version").click()
  await page.getByRole("option", { name: "Static files only (no PHP)" }).click()
  await untilJobDone(page, "POST", /\/api\/v1\/accounts\/[^/]+\/sites$/, () =>
    page.getByRole("button", { name: "Add site" }).last().click(),
  )
  const log = page.getByRole("log", { name: "Job log" })
  await expect(log).toContainText("Edge proxy updated")

  const domains = page.getByRole("table", { name: "Domains" })
  const row = (host: string) =>
    domains
      .getByRole("row")
      .filter({ has: page.getByRole("link", { name: `Open ${host} in a new tab`, exact: true }) })
  const certOf = (host: string) => row(host).getByTestId("cert-status")
  const action = async (host: string, item: string | RegExp) => {
    await row(host)
      .getByRole("button", { name: `Actions for ${host}` })
      .click()
    await page.getByRole("menuitem", { name: item }).click()
  }

  // The primary gets a certificate from the (dev) ACME CA and serves the site.
  await expect(certOf(domain)).toHaveAttribute("data-status", "issued", { timeout: 120_000 })
  await expect(row(www).getByTestId("redirect-badge")).toBeVisible()
  const home = await fetchEdge(domain, true, (a) => a.status === 200)
  expect(home.body).toContain("This site is ready")
  expect(home.names).toBe(`DNS:${domain}`)
  expect(home.issuer).toMatch(/Pebble/)
  // www. sends visitors to the primary; plain HTTP goes to HTTPS.
  const toPrimary = await fetchEdge(www, true, (a) => a.status === 301)
  expect(toPrimary.location).toBe(`https://${domain}:${EDGE_HTTPS}/`)
  const toHttps = await fetchEdge(domain, false, (a) => a.status === 308)
  expect(toHttps.location).toBe(`https://${domain}:${EDGE_HTTPS}/`)

  // Stop redirecting www.: it serves the site itself.
  await untilJobDone(page, "PATCH", /\/api\/v1\/domains\/[^/]+$/, () => action(www, "Stop redirecting"))
  await expect(row(www).getByTestId("redirect-badge")).toHaveCount(0)
  expect((await fetchEdge(www, true, (a) => a.status === 200)).body).toContain("This site is ready")

  // An uploaded certificate: checked by the API, then served by Caddy.
  await page.getByTestId("add-domain").click()
  const addSheet = page.getByRole("dialog", { name: "Add a domain" })
  await addSheet.getByRole("textbox", { name: "Domain" }).fill(shop)
  await untilJobDone(page, "POST", /\/api\/v1\/sites\/[^/]+\/domains$/, () =>
    addSheet.getByRole("button", { name: "Add domain" }).click(),
  )
  const mine = selfSigned(shop)
  const other = selfSigned(`other.${domain}`)
  await action(shop, "Use your own certificate")
  const sheet = page.getByRole("dialog", { name: `Certificate for ${shop}` })
  await sheet.getByLabel("Certificate", { exact: true }).fill(mine.cert)
  await sheet.getByLabel("Private key").fill(other.key)
  await sheet.getByRole("button", { name: "Install certificate" }).click()
  await expect(page.getByText("The private key doesn't belong to this certificate.")).toBeVisible()
  await sheet.getByLabel("Private key").fill(mine.key)
  await untilJobDone(page, "PUT", /\/api\/v1\/domains\/[^/]+\/certificate$/, () =>
    sheet.getByRole("button", { name: "Install certificate" }).click(),
  )
  await expect(certOf(shop)).toHaveAttribute("data-status", "issued", { timeout: 60_000 })
  await expect(row(shop)).toContainText("Your certificate")
  const own = await fetchEdge(shop, true, (a) => a.status === 200 && a.issuer === shop)
  expect(own.names).toBe(`DNS:${shop}`)

  // Back to an automatic certificate.
  await untilJobDone(page, "DELETE", /\/api\/v1\/domains\/[^/]+\/certificate$/, () =>
    action(shop, "Use an automatic certificate"),
  )
  await fetchEdge(shop, true, (a) => a.status === 200 && (a.issuer ?? "").includes("Pebble"))

  // Make www. the primary: the heading follows, and the old primary can be
  // set to redirect to it.
  await untilJobDone(page, "POST", /\/api\/v1\/domains\/[^/]+\/primary$/, () => action(www, "Make primary"))
  await expect(page.getByRole("heading", { name: www, level: 1 })).toBeVisible({ timeout: 30_000 })
  await untilJobDone(page, "PATCH", /\/api\/v1\/domains\/[^/]+$/, () => action(domain, "Redirect to primary"))
  expect((await fetchEdge(domain, true, (a) => a.status === 301)).location).toBe(
    `https://${www}:${EDGE_HTTPS}/`,
  )

  // Deleting the site takes its names off the edge.
  await page.getByRole("button", { name: "Delete site" }).click()
  const confirm = page.getByRole("alertdialog")
  await confirm.getByRole("textbox").fill(www)
  await confirm.getByRole("button", { name: "Delete site" }).click()
  await expect(page).toHaveURL(/\/sites$/, { timeout: 60_000 })
  await fetchEdge(www, false, (a) => a.status === 404)
  await deleteAccount(page, account, user.password)
})

test("site forms check domains and folders before sending", async ({ page, user }) => {
  test.setTimeout(120_000)
  const account = `e2ev${Date.now().toString(36)}`.slice(0, 16)
  await signIn(page, user)
  await expect(page).toHaveURL(/\/dashboard$/)
  await createAccount(page, account)
  await page.goto("/sites")
  await page.getByTestId("new-site").click()
  await page.getByLabel("Domain").fill("http://example.com/x")
  await page.getByLabel("Document root").fill("../etc")
  await page.getByRole("button", { name: "Add site" }).last().click()
  await expect(page.getByText("Enter a domain such as example.com, without http:// or a path.")).toBeVisible()
  await expect(page.getByText(/^Use folder names made of letters/)).toBeVisible()
  await page.getByRole("button", { name: "Cancel" }).click()
  await deleteAccount(page, account, user.password)
})
