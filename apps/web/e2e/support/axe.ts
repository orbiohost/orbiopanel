import AxeBuilder from "@axe-core/playwright"
import type { Page } from "@playwright/test"

import { expect } from "./fixtures"

/** Fails with every WCAG 2.2 AA violation on the page, colour contrast included. */
export async function axe(page: Page, label: string) {
  const scan = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
    .analyze()
  const found = scan.violations.flatMap((v) =>
    v.nodes.map((n) => `${v.id}: ${n.target.join(" ")} ${n.html.slice(0, 120)} ${n.failureSummary ?? ""}`),
  )
  expect(found, label).toEqual([])
}

/** Chooses the panel theme from the top bar, as a user would. */
export async function setPanelTheme(page: Page, theme: "light" | "dark") {
  await page.getByTestId("theme-toggle").click()
  await page.getByRole("menuitemradio", { name: theme === "dark" ? "Dark" : "Light" }).click()
  await expect(page.locator("html")).toHaveClass(new RegExp(`\\b${theme}\\b`))
  // Until the menu has closed, Radix keeps the rest of the page aria-hidden.
  await expect(page.getByRole("menu")).toHaveCount(0)
}
