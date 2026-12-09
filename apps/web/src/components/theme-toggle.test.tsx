import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { NextIntlClientProvider } from "next-intl"
import { ThemeProvider } from "next-themes"
import { describe, expect, it, vi } from "vitest"

import en from "../../messages/en.json"

import { ThemeToggle } from "./theme-toggle"

function renderToggle(onChange?: (t: string) => void) {
  return render(
    <NextIntlClientProvider locale="en" messages={en}>
      <ThemeProvider attribute="class" defaultTheme="system" enableSystem>
        <ThemeToggle onChange={onChange} />
      </ThemeProvider>
    </NextIntlClientProvider>,
  )
}

describe("ThemeToggle", () => {
  it("switches the html class and reports the choice", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    renderToggle(onChange)

    await user.click(screen.getByRole("button", { name: "Change theme" }))
    await user.click(await screen.findByRole("menuitemradio", { name: "Dark" }))
    await waitFor(() => expect(document.documentElement.classList.contains("dark")).toBe(true))
    expect(onChange).toHaveBeenCalledWith("dark")

    await user.click(screen.getByRole("button", { name: "Change theme" }))
    await user.click(await screen.findByRole("menuitemradio", { name: "Light" }))
    await waitFor(() => expect(document.documentElement.classList.contains("light")).toBe(true))
    expect(document.documentElement.classList.contains("dark")).toBe(false)
    expect(onChange).toHaveBeenLastCalledWith("light")
  })

  it("offers all three choices", async () => {
    const user = userEvent.setup()
    renderToggle()
    await user.click(screen.getByRole("button", { name: "Change theme" }))
    const items = await screen.findAllByRole("menuitemradio")
    expect(items.map((i) => i.textContent.trim())).toEqual(["Light", "Dark", "System"])
  })
})
