import { describe, expect, it } from "vitest"

import { formatCount, formatPercent, latest, toRows } from "./stats"

describe("toRows", () => {
  const pts = [
    { t: "2026-12-10T10:00:00Z", v: 1 },
    { t: "2026-12-10T10:01:00Z", v: 2 },
    { t: "2026-12-10T10:05:00Z", v: 3 },
    { t: "bad", v: 9 },
    { t: "2026-12-10T10:06:00Z" },
  ] as { t: string; v?: number }[]

  it("breaks the line over gaps and keeps missing values null", () => {
    const rows = toRows(pts, 60, (p) => ({ v: p.v }))
    expect(rows.map((r) => r.v)).toEqual([1, 2, null, 3, null])
    expect(rows[2]?.t).toBe(Date.parse("2026-12-10T10:02:00Z"))
  })

  it("accepts no points", () => {
    expect(toRows(null, 60, () => ({}))).toEqual([])
  })

  it("finds the newest value", () => {
    const rows = toRows(pts, 60, (p) => ({ v: p.v }))
    expect(latest(rows, "v")).toBe(3)
    expect(latest(rows, "nope")).toBeNull()
  })
})

describe("formatters", () => {
  it("formats percents and counts", () => {
    expect(formatPercent(4.25, "en")).toBe("4.3%")
    expect(formatPercent(42.4, "en")).toBe("42%")
    expect(formatCount(12345, "en")).toBe("12.3K")
  })
})
