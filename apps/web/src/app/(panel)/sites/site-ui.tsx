"use client"

import { Badge } from "@orbiopanel/ui/components/badge"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { cn } from "@orbiopanel/ui/lib/utils"
import { useTranslations } from "next-intl"

import type { DnsResult, Site } from "@/lib/queries"

export type SiteStatus = Site["status"]
export const SITE_BUSY: SiteStatus[] = ["provisioning", "deleting"]

const statusStyle: Record<SiteStatus, string> = {
  provisioning: "bg-secondary text-secondary-foreground",
  deleting: "bg-secondary text-secondary-foreground",
  active: "bg-success/15 text-success",
  error: "bg-destructive/10 text-destructive",
}

export function SiteStatusBadge({ status }: { status: SiteStatus }) {
  const t = useTranslations("sites")
  return (
    <Badge className={cn(statusStyle[status])}>
      {SITE_BUSY.includes(status) ? <Spinner className="size-3" /> : null}
      {t(`status_${status}`)}
    </Badge>
  )
}

export function PhpBadge({ version }: { version: string }) {
  const t = useTranslations("sites")
  return (
    <Badge variant="outline" className="font-normal">
      {version ? t("php_version", { version }) : t("php_static")}
    </Badge>
  )
}

type DnsState = DnsResult["status"] | "unchecked"

const dnsStyle: Record<DnsState, string> = {
  ok: "bg-success/15 text-success",
  mismatch: "bg-destructive/10 text-destructive",
  missing: "bg-warning/15 text-warning",
  unconfigured: "bg-secondary text-secondary-foreground",
  error: "bg-warning/15 text-warning",
  unchecked: "bg-secondary text-secondary-foreground",
}

export function DnsBadge({ result }: { result?: DnsResult }) {
  const t = useTranslations("sites")
  const state: DnsState = result?.status ?? "unchecked"
  return <Badge className={cn(dnsStyle[state])}>{t(`dns_${state}`)}</Badge>
}
