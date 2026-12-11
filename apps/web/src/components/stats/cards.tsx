"use client"

import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import { Progress } from "@orbiopanel/ui/components/progress"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useQuery } from "@tanstack/react-query"
import { ChartArea, HardDrive, ServerCrash, TriangleAlert } from "lucide-react"
import { useLocale, useTranslations } from "next-intl"
import { useState } from "react"

import { DateTime } from "@/components/date-time"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { formatBytes } from "@/lib/format"
import { keys, type AccountDisk, type StatsRange } from "@/lib/queries"
import { formatCount, formatPercent, latest, statsRefetchMs, toRows } from "@/lib/stats"

import { AccountLimits } from "./account-limits"
import { MetricChart, RangePicker, ViewToggle } from "./index"

/** Percent at which disk use shows as a warning (the worker warns too). */
const DISK_WARN = 90

function useFormats() {
  const locale = useLocale()
  const t = useTranslations("stats")
  return {
    pct: (v: number) => formatPercent(v, locale),
    bytes: (v: number) => formatBytes(v, locale),
    rate: (v: number) => t("per_second", { value: formatBytes(v, locale) }),
    count: (v: number) => formatCount(v, locale),
  }
}

function LoadError({ error }: { error: unknown }) {
  const t = useTranslations("stats")
  const errorMessage = useErrorMessage()
  return (
    <Alert variant="destructive">
      <ServerCrash />
      <AlertTitle>{t("unavailable")}</AlertTitle>
      <AlertDescription>{errorMessage(error)}</AlertDescription>
    </Alert>
  )
}

function ChartsSkeleton({ n }: { n: number }) {
  return (
    <div className="grid gap-6 md:grid-cols-2">
      {Array.from({ length: n }, (_, i) => (
        <Skeleton key={i} className="h-48" />
      ))}
    </div>
  )
}

function Usage({
  label,
  used,
  total,
  detail,
}: {
  label: string
  used: number
  total: number | null
  detail?: React.ReactNode
}) {
  const t = useTranslations("stats")
  const locale = useLocale()
  const pct = total && total > 0 ? Math.min(100, Math.round((used / total) * 100)) : null
  const warn = pct !== null && pct >= DISK_WARN
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-baseline justify-between gap-2 text-sm">
        <span className="flex items-center gap-2 font-medium">
          <HardDrive className="text-muted-foreground size-4" /> {label}
        </span>
        <span className="tabular-nums">
          {total
            ? t("disk_of", { used: formatBytes(used, locale), total: formatBytes(total, locale) })
            : t("disk_used", { used: formatBytes(used, locale) })}
        </span>
      </div>
      {pct !== null ? <Progress value={pct} aria-label={t("disk_percent", { percent: pct })} /> : null}
      {warn ? (
        <p className="text-warning flex items-center gap-1.5 text-xs font-medium">
          <TriangleAlert className="size-3.5" /> {t("disk_warning", { percent: pct })}
        </p>
      ) : null}
      {detail ? <div className="text-muted-foreground text-xs">{detail}</div> : null}
    </div>
  )
}

/** The server's CPU, memory, network and disk (admin dashboard). */
export function HostStatsCard() {
  const t = useTranslations("stats")
  const f = useFormats()
  const [range, setRange] = useState<StatsRange>("24h")
  const [table, setTable] = useState(false)
  const q = useQuery({
    queryKey: keys.hostStats(range),
    queryFn: () => call(api.GET("/api/v1/stats/host", { params: { query: { range } } })),
    refetchInterval: statsRefetchMs(range),
  })
  const step = q.data?.step_seconds ?? 60
  const rows = toRows(q.data?.points, step, (p) => ({
    cpu: p.cpu_percent,
    mem: p.memory_used_bytes,
    memTotal: p.memory_total_bytes,
    rx: p.net_rx_bps,
    tx: p.net_tx_bps,
    disk: p.disk_used_bytes,
    diskTotal: p.disk_total_bytes,
  }))
  const memTotal = latest(rows, "memTotal")
  const disk = latest(rows, "disk")
  const diskTotal = latest(rows, "diskTotal")
  return (
    <Card className="lg:col-span-3">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ChartArea className="text-muted-foreground size-4" /> {t("host_title")}
        </CardTitle>
        <CardDescription>{t("host_desc")}</CardDescription>
        <CardAction className="flex flex-wrap items-center justify-end gap-2">
          <ViewToggle table={table} onChange={setTable} />
          <RangePicker value={range} onChange={setRange} />
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-6">
        {q.isError ? (
          <LoadError error={q.error} />
        ) : q.isPending ? (
          <ChartsSkeleton n={4} />
        ) : (
          <>
            <div className="grid gap-6 md:grid-cols-2 xl:grid-cols-3">
              <MetricChart
                title={t("cpu")}
                rows={rows}
                series={[{ key: "cpu", label: t("cpu"), slot: 1 }]}
                format={f.pct}
                range={range}
                max={100}
                table={table}
              />
              <MetricChart
                title={t("memory")}
                rows={rows}
                series={[{ key: "mem", label: t("memory"), slot: 1 }]}
                format={f.bytes}
                range={range}
                max={memTotal ?? undefined}
                table={table}
              />
              <MetricChart
                title={t("network")}
                rows={rows}
                series={[
                  { key: "rx", label: t("net_in"), slot: 1 },
                  { key: "tx", label: t("net_out"), slot: 2 },
                ]}
                format={f.rate}
                range={range}
                table={table}
              />
            </div>
            {disk !== null ? <Usage label={t("disk_host")} used={disk} total={diskTotal} /> : null}
          </>
        )}
      </CardContent>
    </Card>
  )
}

function DiskDetail({ disk }: { disk: AccountDisk }) {
  const t = useTranslations("stats")
  return (
    <>
      {!disk.complete ? <p>{t("disk_partial")}</p> : null}
      <p>
        {t("disk_measured")} <DateTime value={disk.measured_at} relative />
      </p>
    </>
  )
}

/** One hosting account's usage. */
export function AccountStatsCard({ accountId, picker }: { accountId: string; picker?: React.ReactNode }) {
  const t = useTranslations("stats")
  const f = useFormats()
  const [range, setRange] = useState<StatsRange>("24h")
  const [table, setTable] = useState(false)
  const q = useQuery({
    queryKey: keys.accountStats(accountId, range),
    queryFn: () =>
      call(api.GET("/api/v1/accounts/{id}/stats", { params: { path: { id: accountId }, query: { range } } })),
    refetchInterval: statsRefetchMs(range),
  })
  const step = q.data?.step_seconds ?? 60
  const rows = toRows(q.data?.points, step, (p) => ({
    cpu: p.cpu_percent,
    mem: p.memory_bytes,
    memLimit: p.memory_limit_bytes,
    rx: p.net_rx_bps,
    tx: p.net_tx_bps,
    rd: p.disk_read_bps,
    wr: p.disk_write_bps,
  }))
  const disk = q.data?.disk
  return (
    <Card className="lg:col-span-3">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ChartArea className="text-muted-foreground size-4" /> {t("account_title")}
        </CardTitle>
        <CardDescription>{t("account_desc")}</CardDescription>
        <CardAction className="flex flex-wrap items-center justify-end gap-2">
          {picker}
          <ViewToggle table={table} onChange={setTable} />
          <RangePicker value={range} onChange={setRange} />
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-6">
        {q.isError ? (
          <LoadError error={q.error} />
        ) : q.isPending ? (
          <ChartsSkeleton n={4} />
        ) : (
          <>
            <div className="grid gap-6 md:grid-cols-2">
              <MetricChart
                title={t("cpu")}
                hint={t("cpu_account_hint")}
                rows={rows}
                series={[{ key: "cpu", label: t("cpu"), slot: 1 }]}
                format={f.pct}
                range={range}
                table={table}
              />
              <MetricChart
                title={t("memory")}
                rows={rows}
                series={[{ key: "mem", label: t("memory"), slot: 1 }]}
                format={f.bytes}
                range={range}
                max={latest(rows, "memLimit") ?? undefined}
                table={table}
              />
              <MetricChart
                title={t("network")}
                rows={rows}
                series={[
                  { key: "rx", label: t("net_in"), slot: 1 },
                  { key: "tx", label: t("net_out"), slot: 2 },
                ]}
                format={f.rate}
                range={range}
                table={table}
              />
              <MetricChart
                title={t("disk_io")}
                rows={rows}
                series={[
                  { key: "rd", label: t("disk_read"), slot: 1 },
                  { key: "wr", label: t("disk_write"), slot: 2 },
                ]}
                format={f.rate}
                range={range}
                table={table}
              />
            </div>
            {disk ? (
              <Usage
                label={t("disk")}
                used={disk.used_bytes}
                total={disk.limit_bytes > 0 ? disk.limit_bytes : null}
                detail={<DiskDetail disk={disk} />}
              />
            ) : (
              <p className="text-muted-foreground text-xs">{t("disk_pending")}</p>
            )}
            <AccountLimits accountId={accountId} />
          </>
        )}
      </CardContent>
    </Card>
  )
}

/** A site's requests and bandwidth (site detail). */
export function SiteTrafficCard({ siteId }: { siteId: string }) {
  const t = useTranslations("stats")
  const f = useFormats()
  const [range, setRange] = useState<StatsRange>("24h")
  const [table, setTable] = useState(false)
  const q = useQuery({
    queryKey: keys.siteStats(siteId, range),
    queryFn: () =>
      call(api.GET("/api/v1/sites/{id}/stats", { params: { path: { id: siteId }, query: { range } } })),
    refetchInterval: statsRefetchMs(range),
  })
  const step = q.data?.step_seconds ?? 60
  const rows = toRows(q.data?.points, step, (p) => ({ req: p.requests, bytes: p.bytes }))
  const stepLabel = step === 60 ? t("step_60") : step === 300 ? t("step_300") : t("step_3600")
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ChartArea className="text-muted-foreground size-4" /> {t("site_title")}
        </CardTitle>
        <CardDescription>
          {q.data
            ? t("site_totals", {
                requests: f.count(q.data.total_requests),
                bytes: f.bytes(q.data.total_bytes),
                range: t(`range_${range}`),
              })
            : t("site_desc")}
        </CardDescription>
        <CardAction className="flex flex-wrap items-center justify-end gap-2">
          <ViewToggle table={table} onChange={setTable} />
          <RangePicker value={range} onChange={setRange} />
        </CardAction>
      </CardHeader>
      <CardContent>
        {q.isError ? (
          <LoadError error={q.error} />
        ) : q.isPending ? (
          <ChartsSkeleton n={2} />
        ) : (
          <div className="grid gap-6 md:grid-cols-2">
            <MetricChart
              title={t("requests")}
              hint={t("per_step", { step: stepLabel })}
              rows={rows}
              series={[{ key: "req", label: t("requests"), slot: 1 }]}
              format={f.count}
              range={range}
              table={table}
            />
            <MetricChart
              title={t("bandwidth")}
              hint={t("per_step", { step: stepLabel })}
              rows={rows}
              series={[{ key: "bytes", label: t("bandwidth"), slot: 1 }]}
              format={f.bytes}
              range={range}
              table={table}
            />
          </div>
        )}
      </CardContent>
    </Card>
  )
}

/** An app's usage and traffic (app detail). */
export function AppStatsCard({ appId }: { appId: string }) {
  const t = useTranslations("stats")
  const f = useFormats()
  const [range, setRange] = useState<StatsRange>("24h")
  const [table, setTable] = useState(false)
  const q = useQuery({
    queryKey: keys.appStats(appId, range),
    queryFn: () =>
      call(api.GET("/api/v1/apps/{id}/stats", { params: { path: { id: appId }, query: { range } } })),
    refetchInterval: statsRefetchMs(range),
  })
  const step = q.data?.step_seconds ?? 60
  const rows = toRows(q.data?.points, step, (p) => ({
    cpu: p.cpu_percent,
    mem: p.memory_bytes,
    memLimit: p.memory_limit_bytes,
    rx: p.net_rx_bps,
    tx: p.net_tx_bps,
    req: p.requests,
  }))
  const stepLabel = step === 60 ? t("step_60") : step === 300 ? t("step_300") : t("step_3600")
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ChartArea className="text-muted-foreground size-4" /> <h2>{t("app_title")}</h2>
        </CardTitle>
        <CardDescription>
          {q.data
            ? t("site_totals", {
                requests: f.count(q.data.total_requests),
                bytes: f.bytes(q.data.total_bytes),
                range: t(`range_${range}`),
              })
            : t("app_desc")}
        </CardDescription>
        <CardAction className="flex flex-wrap items-center justify-end gap-2">
          <ViewToggle table={table} onChange={setTable} />
          <RangePicker value={range} onChange={setRange} />
        </CardAction>
      </CardHeader>
      <CardContent>
        {q.isError ? (
          <LoadError error={q.error} />
        ) : q.isPending ? (
          <ChartsSkeleton n={4} />
        ) : (
          <div className="grid gap-6 md:grid-cols-2">
            <MetricChart
              title={t("cpu")}
              hint={t("cpu_account_hint")}
              rows={rows}
              series={[{ key: "cpu", label: t("cpu"), slot: 1 }]}
              format={f.pct}
              range={range}
              table={table}
            />
            <MetricChart
              title={t("memory")}
              rows={rows}
              series={[{ key: "mem", label: t("memory"), slot: 1 }]}
              format={f.bytes}
              range={range}
              max={latest(rows, "memLimit") ?? undefined}
              table={table}
            />
            <MetricChart
              title={t("requests")}
              hint={t("per_step", { step: stepLabel })}
              rows={rows}
              series={[{ key: "req", label: t("requests"), slot: 1 }]}
              format={f.count}
              range={range}
              table={table}
            />
            <MetricChart
              title={t("network")}
              rows={rows}
              series={[
                { key: "rx", label: t("net_in"), slot: 1 },
                { key: "tx", label: t("net_out"), slot: 2 },
              ]}
              format={f.rate}
              range={range}
              table={table}
            />
          </div>
        )}
      </CardContent>
    </Card>
  )
}
