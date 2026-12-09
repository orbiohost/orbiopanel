"use client"

import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import { Badge } from "@orbiopanel/ui/components/badge"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Progress } from "@orbiopanel/ui/components/progress"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useQuery } from "@tanstack/react-query"
import { Activity, BellOff, ChartArea, Cpu, ServerCrash, ShieldAlert, ShieldCheck } from "lucide-react"
import Link from "next/link"
import { useLocale, useTranslations } from "next-intl"

import { DateTime } from "@/components/date-time"
import { PageHeader } from "@/components/page-header"
import { NotificationList } from "@/components/panel/notifications-menu"
import { useActionLabel } from "@/hooks/use-action-label"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { formatBytes, splitDuration } from "@/lib/format"
import { keys, useMeData, useNotifications, useSystemInfo, type ActivityItem } from "@/lib/queries"

function Stat({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="space-y-1">
      <dt className="text-muted-foreground text-xs">{label}</dt>
      <dd className="truncate text-sm font-medium">{value}</dd>
    </div>
  )
}

function SystemCard() {
  const t = useTranslations("dashboard")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const q = useSystemInfo(true)

  if (q.isError) {
    return (
      <Alert variant="destructive">
        <ServerCrash />
        <AlertTitle>{t("system_unavailable")}</AlertTitle>
        <AlertDescription>{errorMessage(q.error)}</AlertDescription>
      </Alert>
    )
  }
  const s = q.data
  const memUsed = s ? s.memory_total_bytes - s.memory_available_bytes : 0
  const memPct = s && s.memory_total_bytes > 0 ? Math.round((memUsed / s.memory_total_bytes) * 100) : 0
  const up = splitDuration(s?.uptime_seconds ?? 0)
  const load = s?.load ?? []

  return (
    <Card className="lg:col-span-2">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Cpu className="text-muted-foreground size-4" /> {t("system_title")}
        </CardTitle>
        <CardDescription>{s ? s.hostname : <Skeleton className="h-4 w-32" />}</CardDescription>
        <CardAction>
          {s ? (
            <Badge variant="outline" className="font-mono text-xs">
              agent {s.agent_version}
            </Badge>
          ) : null}
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-6">
        {s ? (
          <>
            <dl className="grid grid-cols-2 gap-4 sm:grid-cols-4">
              <Stat label={t("os")} value={s.os} />
              <Stat label={t("kernel")} value={<span className="font-mono">{s.kernel}</span>} />
              <Stat label={t("cpus")} value={t("cpu_count", { count: s.cpu_count, arch: s.arch })} />
              <Stat label={t("uptime")} value={t("uptime_value", up)} />
            </dl>
            <div className="grid gap-6 sm:grid-cols-2">
              <div className="space-y-2">
                <div className="flex justify-between text-sm">
                  <span className="text-muted-foreground">{t("memory")}</span>
                  <span className="tabular-nums">
                    {formatBytes(memUsed, locale)} / {formatBytes(s.memory_total_bytes, locale)}
                  </span>
                </div>
                <Progress value={memPct} aria-label={t("memory_used", { percent: memPct })} />
              </div>
              <div className="space-y-2">
                <div className="flex justify-between text-sm">
                  <span className="text-muted-foreground">{t("load")}</span>
                  <span className="font-mono tabular-nums">{load.map((l) => l.toFixed(2)).join("  ")}</span>
                </div>
                <p className="text-muted-foreground text-xs">{t("load_hint")}</p>
              </div>
            </div>
          </>
        ) : (
          <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-10" />
            ))}
          </div>
        )}
      </CardContent>
    </Card>
  )
}

function SecurityCard() {
  const t = useTranslations("dashboard")
  const me = useMeData()
  const protectedByMfa = me.mfa.totp || me.mfa.passkeys > 0
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          {protectedByMfa ? (
            <ShieldCheck className="text-success size-4" />
          ) : (
            <ShieldAlert className="text-warning size-4" />
          )}
          {t("security_title")}
        </CardTitle>
        <CardDescription>{protectedByMfa ? t("security_ok") : t("security_weak")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        <div className="flex justify-between">
          <span className="text-muted-foreground">{t("totp")}</span>
          <span>{me.mfa.totp ? t("on") : t("off")}</span>
        </div>
        <div className="flex justify-between">
          <span className="text-muted-foreground">{t("passkeys")}</span>
          <span className="tabular-nums">{me.mfa.passkeys}</span>
        </div>
        {me.mfa.totp ? (
          <div className="flex justify-between">
            <span className="text-muted-foreground">{t("backup_codes")}</span>
            <span className="tabular-nums">{me.mfa.backup_codes_remaining}</span>
          </div>
        ) : null}
        <Button asChild variant={protectedByMfa ? "outline" : "default"} size="sm" className="mt-2 w-full">
          <Link href="/settings/security">{protectedByMfa ? t("manage_security") : t("enable_2fa")}</Link>
        </Button>
      </CardContent>
    </Card>
  )
}

function MetricsPlaceholder({ wide }: { wide: boolean }) {
  const t = useTranslations("dashboard")
  return (
    <Card className={wide ? "lg:col-span-3" : "lg:col-span-2"}>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ChartArea className="text-muted-foreground size-4" /> {t("metrics_title")}
        </CardTitle>
      </CardHeader>
      <CardContent>
        <Empty className="border-border rounded-lg border border-dashed py-10">
          <EmptyHeader>
            <EmptyTitle>{t("metrics_soon_title")}</EmptyTitle>
            <EmptyDescription>{t("metrics_soon_body")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      </CardContent>
    </Card>
  )
}

function ActivityCard() {
  const t = useTranslations("dashboard")
  const label = useActionLabel()
  const q = useQuery({
    queryKey: [...keys.activity, "recent"],
    queryFn: () => call(api.GET("/api/v1/me/activity", { params: { query: { limit: 8 } } })),
  })
  const items: ActivityItem[] = q.data?.items ?? []
  return (
    <Card className="lg:col-span-2">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Activity className="text-muted-foreground size-4" /> {t("activity_title")}
        </CardTitle>
        <CardAction>
          <Button asChild variant="ghost" size="sm">
            <Link href="/settings/activity">{t("view_all")}</Link>
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        {q.isPending ? (
          <div className="space-y-3">
            {[0, 1, 2].map((i) => (
              <Skeleton key={i} className="h-5" />
            ))}
          </div>
        ) : items.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("activity_empty")}</p>
        ) : (
          <ul className="divide-y">
            {items.map((a) => (
              <li key={a.id} className="flex items-center justify-between gap-4 py-2.5 text-sm">
                <span className="flex min-w-0 items-center gap-2">
                  {a.result !== "success" ? (
                    <Badge variant="destructive" className="shrink-0">
                      {t(`result_${a.result === "denied" ? "denied" : "error"}`)}
                    </Badge>
                  ) : null}
                  <span className="truncate">{label(a.action)}</span>
                </span>
                <span className="text-muted-foreground shrink-0 text-xs">
                  <DateTime value={a.at} relative />
                </span>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}

function AlertsCard() {
  const t = useTranslations("dashboard")
  const q = useNotifications()
  const items = (q.data?.items ?? []).slice(0, 5)
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("alerts_title")}</CardTitle>
      </CardHeader>
      <CardContent className="px-0">
        {q.isPending ? (
          <div className="space-y-3 px-6">
            <Skeleton className="h-5" />
            <Skeleton className="h-5" />
          </div>
        ) : items.length === 0 ? (
          <Empty className="py-6">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <BellOff />
              </EmptyMedia>
              <EmptyDescription>{t("alerts_empty")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <NotificationList items={items} compact />
        )}
      </CardContent>
    </Card>
  )
}

export function Dashboard() {
  const t = useTranslations("dashboard")
  const me = useMeData()
  return (
    <>
      <PageHeader title={t("greeting", { name: me.name })} description={t("subtitle")} />
      <div className="grid gap-4 lg:grid-cols-3">
        {me.role === "admin" ? <SystemCard /> : <MetricsPlaceholder wide={false} />}
        <SecurityCard />
        {me.role === "admin" ? <MetricsPlaceholder wide /> : null}
        <ActivityCard />
        <AlertsCard />
      </div>
    </>
  )
}
