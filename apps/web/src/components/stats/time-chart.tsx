"use client"

// Recharts draws in the browser only (see ./index.tsx): its inline styles
// are set through the DOM, which the strict CSP allows, while server-
// rendered style attributes would be blocked.
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts"

import type { Row } from "@/lib/stats"

import { SWATCH, type Series } from "./series"

export type TimeChartProps = {
  rows: Row[]
  series: Series[]
  format: (v: number) => string
  formatTime: (t: number) => string
  formatTooltipTime: (t: number) => string
  /** Upper end of the value axis; defaults to the data's maximum. */
  max?: number
  label: string
}

type TipProps = {
  active?: boolean
  label?: number
  payload?: { dataKey?: string | number; value?: number | null }[]
  series: Series[]
  format: (v: number) => string
  formatTime: (t: number) => string
}

/** Crosshair tooltip: the time and every series' value, in text colours. */
function ChartTooltip({ active, label: t, payload, series, format, formatTime }: TipProps) {
  if (!active || t === undefined || !payload?.length) return null
  return (
    <div className="bg-popover text-popover-foreground rounded-md border px-3 py-2 text-xs shadow-md">
      <div className="text-muted-foreground mb-1">{formatTime(t)}</div>
      {series.map((s) => {
        const v = payload.find((p) => p.dataKey === s.key)?.value
        return (
          <div key={s.key} className="flex items-center gap-2">
            <span aria-hidden className={`inline-block h-0.5 w-3 rounded-full ${SWATCH[s.slot]}`} />
            <span className="text-muted-foreground">{s.label}</span>
            <span className="ml-auto pl-3 font-medium tabular-nums">
              {typeof v === "number" ? format(v) : "–"}
            </span>
          </div>
        )
      })}
    </div>
  )
}

export function TimeChart({
  rows,
  series,
  format,
  formatTime,
  formatTooltipTime,
  max,
  label,
}: TimeChartProps) {
  return (
    <div role="img" aria-label={label} className="h-40 w-full">
      <ResponsiveContainer width="100%" height="100%">
        <AreaChart data={rows} margin={{ top: 6, right: 8, bottom: 0, left: 0 }} accessibilityLayer={false}>
          <CartesianGrid vertical={false} stroke="var(--border)" strokeWidth={1} />
          <XAxis
            dataKey="t"
            type="number"
            scale="time"
            domain={["dataMin", "dataMax"]}
            tickFormatter={formatTime}
            tick={{ fill: "var(--muted-foreground)", fontSize: 11 }}
            tickLine={false}
            axisLine={false}
            minTickGap={40}
          />
          <YAxis
            width={64}
            tickFormatter={format}
            tick={{ fill: "var(--muted-foreground)", fontSize: 11 }}
            tickLine={false}
            axisLine={false}
            tickCount={3}
            domain={[0, max ?? "auto"]}
            allowDataOverflow={false}
          />
          <Tooltip
            content={<ChartTooltip series={series} format={format} formatTime={formatTooltipTime} />}
            cursor={{ stroke: "var(--muted-foreground)", strokeWidth: 1 }}
            isAnimationActive={false}
          />
          {series.map((s) => (
            <Area
              key={s.key}
              dataKey={s.key}
              name={s.label}
              type="monotone"
              stroke={`var(--series-${s.slot})`}
              strokeWidth={2}
              strokeLinejoin="round"
              strokeLinecap="round"
              fill={`var(--series-${s.slot})`}
              fillOpacity={0.1}
              connectNulls={false}
              dot={false}
              activeDot={{ r: 4, strokeWidth: 2, stroke: "var(--card)" }}
              isAnimationActive={false}
            />
          ))}
        </AreaChart>
      </ResponsiveContainer>
    </div>
  )
}
