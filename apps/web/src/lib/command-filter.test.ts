import { describe, expect, it } from "vitest"

import { commandScore } from "./command-filter"

describe("commandScore", () => {
  it("shows everything for an empty search", () => {
    expect(commandScore("Dashboard", "")).toBe(1)
    expect(commandScore("Dashboard", "   ")).toBe(1)
  })

  it("ranks exact > prefix > word prefix > substring", () => {
    const exact = commandScore("dns", "dns")
    const prefix = commandScore("Databases", "data")
    const word = commandScore("Switch to dark theme", "dark")
    const inside = commandScore("Databases", "base")
    expect(exact).toBeGreaterThan(prefix)
    expect(prefix).toBeGreaterThan(word)
    expect(word).toBeGreaterThan(inside)
    expect(inside).toBeGreaterThan(0)
  })

  it("matches keywords and is case-insensitive", () => {
    expect(commandScore("DNS", "zone", ["zone", "records"])).toBeGreaterThan(0)
    expect(commandScore("Settings", "PROFILE", ["profile"])).toBeGreaterThan(0)
  })

  it("requires every word to match", () => {
    expect(commandScore("Sign out", "sign out")).toBeGreaterThan(0)
    expect(commandScore("Sign out", "sign in")).toBe(0)
  })

  it("works with Hindi labels", () => {
    expect(commandScore("डैशबोर्ड", "डैश")).toBeGreaterThan(0)
    expect(commandScore("सेटिंग्स", "खाता", ["खाता", "प्रोफ़ाइल"])).toBeGreaterThan(0)
    expect(commandScore("सेटिंग्स", "ईमेल")).toBe(0)
  })
})
