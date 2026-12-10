"use client"

import { Button } from "@orbiopanel/ui/components/button"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import dynamic from "next/dynamic"
import { useLocale, useTranslations } from "next-intl"
import { useId } from "react"

import type { StatsRange } from "@/lib/queries"
import { latest, STATS_RANGES, timeFormat, type Row } from "@/lib/stats"

import { SWATCH, type Series } from "./series"

export type { Series }

// Client only: no chart markup (and no style attributes) in the server
// HTML, which the nonce-based CSP would block.
const TimeChart = dynamic(() => import("./time-chart").then((m) => m.TimeChart), {
  ssr: false,
  loading: () => <Skeleton className="h-40 w-full" />,
})

export function RangePicker({ value, onChange }: { value: StatsRange; onChange: (r: StatsRange) => void }) {
  const t = useTranslations("stats")
  return (
    <div role="group" aria-label={t("range_label")} className="bg-muted inline-flex rounded-md p-0.5">
      {STATS_RANGES.map((r) => (
        <Button
          key={r}
          type="button"
          size="sm"
          variant={r === value ? "secondary" : "ghost"}
          aria-pressed={r === value}
          className="h-7 px-2.5 text-xs"
          onClick={() => onChange(r)}
        >
          {t(`range_${r}`)}
        </Button>
      ))}
    </div>
  )
}

export function ViewToggle({ table, onChange }: { table: boolean; onChange: (table: boolean) => void }) {
  const t = useTranslations("stats")
  return (
    <Button type="button" variant="ghost" size="sm" className="h-7 text-xs" onClick={() => onChange(!table)}>
      {table ? t("show_chart") : t("show_table")}
    </Button>
  )
}

function Legend({ series }: { series: Series[] }) {
  return (
    <ul className="text-muted-foreground flex gap-3 text-xs">
      {series.map((s) => (
        <li key={s.key} className="flex items-center gap-1.5">
          <span aria-hidden className={`inline-block h-0.5 w-3 rounded-full ${SWATCH[s.slot]}`} />
          {s.label}
        </li>
      ))}
    </ul>
  )
}

/**
 * One small-multiple: a titled chart with its newest value as the
 * headline, a legend for two series, and a table in place of the chart
 * when asked.
 */
export function MetricChart({
  title,
  rows,
  series,
  format,
  range,
  max,
  table,
  headline,
  hint,
}: {
  title: string
  rows: Row[]
  series: Series[]
  format: (v: number) => string
  range: StatsRange
  max?: number
  table: boolean
  headline?: string
  hint?: string
}) {
  const t = useTranslations("stats")
  const locale = useLocale()
  const id = useId()
  const axis = timeFormat(range, locale)
  const full = timeFormat(range, locale, true)
  const first = series[0]
  const now = headline ?? (first ? fmt(latest(rows, first.key), format) : "–")
  const hasData = rows.some((r) => series.some((s) => typeof r[s.key] === "number"))
  return (
    <section aria-labelledby={id} className="min-w-0 space-y-2">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 id={id} className="text-sm font-medium">
          {title}
        </h3>
        {series.length > 1 ? <Legend series={series} /> : <span className="text-sm tabular-nums">{now}</span>}
      </div>
      {hint ? <p className="text-muted-foreground text-xs">{hint}</p> : null}
      {!hasData ? (
        <p className="text-muted-foreground flex h-40 items-center justify-center rounded-md border border-dashed px-4 text-center text-xs">
          {t("no_data")}
        </p>
      ) : table ? (
        <div className="max-h-40 overflow-auto rounded-md border">
          <table className="w-full text-xs">
            <caption className="sr-only">{title}</caption>
            <thead className="bg-muted sticky top-0">
              <tr>
                <th scope="col" className="px-2 py-1 text-left font-medium">
                  {t("time")}
                </th>
                {series.map((s) => (
                  <th key={s.key} scope="col" className="px-2 py-1 text-right font-medium">
                    {s.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows
                .filter((r) => series.some((s) => typeof r[s.key] === "number"))
                .toReversed()
                .map((r) => (
                  <tr key={r.t} className="border-t">
                    <td className="px-2 py-1 tabular-nums">{full.format(r.t)}</td>
                    {series.map((s) => (
                      <td key={s.key} className="px-2 py-1 text-right tabular-nums">
                        {fmt(r[s.key] ?? null, format)}
                      </td>
                    ))}
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
      ) : (
        <TimeChart
          rows={rows}
          series={series}
          format={format}
          formatTime={(v) => axis.format(v)}
          formatTooltipTime={(v) => full.format(v)}
          max={max}
          label={t("chart_label", { title, range: t(`range_${range}`), value: now })}
        />
      )}
    </section>
  )
}

function fmt(v: number | null, format: (v: number) => string): string {
  return v === null ? "–" : format(v)
}
