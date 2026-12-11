import { execFileSync } from "node:child_process"

import { axe } from "./support/axe"
import { expect, signIn, test } from "./support/fixtures"

// Phase 3 step 5: the security centre drives the agent's nftables table.
// In development the agent applies it inside the orbiopanel-dev-fw-1
// container's network namespace, never on this machine's own firewall.
function ruleset(): string {
  try {
    return execFileSync(
      "docker",
      ["exec", "orbiopanel-dev-fw-1", "nft", "list", "table", "inet", "orbiopanel"],
      {
        encoding: "utf8",
        stdio: ["ignore", "pipe", "ignore"],
      },
    )
  } catch {
    return ""
  }
}

test("the firewall is turned on, blocks an address and is turned off", async ({ page, user }) => {
  test.setTimeout(120_000)
  await signIn(page, user)
  await page.goto("/security")
  await expect(page.getByTestId("security-score")).toBeVisible()
  await expect(page.getByTestId("check-admins_mfa")).toBeVisible()
  await expect(page.getByTestId("check-firewall")).toHaveAttribute("data-status", /warn|pass/)
  await axe(page, "security")

  // On, with 8080 open besides the always-open ports (SSH, web and, as the
  // dev agent manages a mail server, mail).
  const enabled = page.getByTestId("firewall-enabled")
  if ((await enabled.getAttribute("aria-checked")) !== "true") await enabled.click()
  await page.getByLabel("Open TCP ports").fill("53, 8080")
  await page.getByLabel("Open UDP ports").fill("53")
  await page.getByTestId("save-firewall").click()
  await expect(page.getByText("Firewall saved")).toBeVisible()
  await expect(page.getByTestId("firewall-state")).toHaveText("Active")
  await expect.poll(ruleset).toContain("tcp dport { 22, 25, 53, 80, 443, 465, 587, 993, 8080 } accept")
  await expect(page.getByTestId("check-firewall")).toHaveAttribute("data-status", "pass")

  // Block a network for a day; it reaches the table, then is lifted.
  await page.getByTestId("add-block").click()
  const dialog = page.getByRole("dialog", { name: "Block an address" })
  await dialog.getByLabel("Address or network").fill("203.0.113.9/24")
  await dialog.getByLabel("Reason (optional)").fill("e2e scanner")
  await dialog.getByTestId("confirm-block").click()
  await expect(page.getByText("203.0.113.0/24 blocked")).toBeVisible()
  await expect.poll(ruleset).toContain("203.0.113.0/24")
  const row = page.getByRole("row").filter({ hasText: "203.0.113.0/24" })
  await row.getByRole("button", { name: "Unblock 203.0.113.0/24" }).click()
  await page.getByRole("alertdialog").getByRole("button", { name: "Unblock" }).click()
  await expect(page.getByText("Address unblocked")).toBeVisible()
  await expect.poll(ruleset).not.toContain("203.0.113.0/24")

  // Blocking 127.0.0.1 (the address this browser comes from) is refused.
  await page.getByTestId("add-block").click()
  await dialog.getByLabel("Address or network").fill("127.0.0.1")
  await dialog.getByTestId("confirm-block").click()
  await expect(
    page.getByText(/That would block your own address|Enter an IPv4 or IPv6 address/),
  ).toBeVisible()
  await dialog.getByRole("button", { name: "Cancel" }).click()

  // Sign-in activity lists this session's sign-in.
  await expect(page.getByRole("table", { name: "Sign-in activity" })).toContainText(user.email)

  // Off again: the table is removed.
  await page.getByTestId("firewall-enabled").click()
  await page.getByTestId("save-firewall").click()
  await expect(page.getByText("Firewall saved")).toBeVisible()
  await expect(page.getByTestId("firewall-state")).toHaveText("Not active")
  await expect.poll(ruleset).toBe("")
})
