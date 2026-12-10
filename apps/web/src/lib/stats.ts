import type { StatsRange } from "@/lib/queries"

export const STATS_RANGES: StatsRange[] = ["1h", "24h", "7d", "30d"]

/** How often stats refetch: about one new point per refetch. */
export function statsRefetchMs(range: StatsRange): number {
  return range === "1h" ? 60_000 : range === "24h" ? 300_000 : 900_000
}

/** One chart row: time (ms) and one value per series; null draws a gap. */
export type Row = { t: number } & Record<string, number | null>

/**
 * Turns API points into chart rows. Points are only stored for minutes
 * with data, so where two points are more than one and a half steps apart
 * a null row is inserted and the line breaks instead of bridging the gap.
 */
export function toRows<P extends { t: string }>(
  points: P[] | null | undefined,
  stepSeconds: number,
  pick: (p: P) => Record<string, number | null | undefined>,
): Row[] {
  const rows: Row[] = []
  const step = stepSeconds * 1000
  let prev: number | null = null
  for (const p of points ?? []) {
    const t = Date.parse(p.t)
    if (!Number.isFinite(t)) continue
    const values = pick(p)
    if (prev !== null && t - prev > step * 1.5) {
      const gap: Row = { t: prev + step }
      for (const k of Object.keys(values)) gap[k] = null
      rows.push(gap)
    }
    const row: Row = { t }
    for (const [k, v] of Object.entries(values))
      row[k] = typeof v === "number" && Number.isFinite(v) ? v : null
    rows.push(row)
    prev = t
  }
  return rows
}

/** The newest non-null value of key, or null. */
export function latest(rows: Row[], key: string): number | null {
  for (let i = rows.length - 1; i >= 0; i--) {
    const v = rows[i]?.[key]
    if (typeof v === "number") return v
  }
  return null
}

/** Axis and tooltip time format for a range. */
export function timeFormat(range: StatsRange, locale: string, withDate = false): Intl.DateTimeFormat {
  if (range === "1h" || (range === "24h" && !withDate)) {
    return new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit" })
  }
  if (range === "24h" || withDate) {
    return new Intl.DateTimeFormat(locale, {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    })
  }
  return new Intl.DateTimeFormat(locale, { month: "short", day: "numeric" })
}

export function formatPercent(v: number, locale: string): string {
  return `${new Intl.NumberFormat(locale, { maximumFractionDigits: v < 10 ? 1 : 0 }).format(v)}%`
}

export function formatCount(v: number, locale: string): string {
  return new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(v)
}
