import { execFileSync } from "node:child_process"

import { expect, signIn, test } from "./support/fixtures"

// Phase 3 step 6: CrowdSec's decisions, read and lifted through the agent's
// cscli in the orbiopanel-dev-crowdsec-1 container. The decision is added
// with cscli, as an admin would by hand.
function cscli(...args: string[]): string {
  return execFileSync("docker", ["exec", "orbiopanel-dev-crowdsec-1", "cscli", ...args], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  })
}

test("a CrowdSec decision is listed and lifted", async ({ page, user }) => {
  test.setTimeout(90_000)
  // A documentation address that no other test uses, unique per run.
  const ip = `192.0.2.${(Date.now() % 250) + 2}`
  cscli("decisions", "add", "--ip", ip, "--duration", "1h", "--reason", "e2e probe")
  try {
    await signIn(page, user)
    await page.goto("/security")
    const table = page.getByRole("table", { name: "CrowdSec decisions" })
    const row = table.getByRole("row").filter({ hasText: ip })
    await expect(row).toBeVisible()
    await expect(row).toContainText("e2e probe")
    await expect(page.getByTestId("check-crowdsec")).toHaveAttribute("data-status", /warn|pass/)

    await row.getByRole("button", { name: `Lift the decision for ${ip}` }).click()
    await page.getByRole("alertdialog").getByRole("button", { name: "Lift" }).click()
    await expect(page.getByText("Decision lifted")).toBeVisible()
    await expect(row).toHaveCount(0)
    expect(cscli("decisions", "list", "--ip", ip, "-o", "json").trim()).toMatch(/^(null|\[\])$/)
  } finally {
    try {
      cscli("decisions", "delete", "--ip", ip)
    } catch {
      // already lifted
    }
  }
})
