"use client"

import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { cn } from "@orbiopanel/ui/lib/utils"
import { useQuery } from "@tanstack/react-query"
import { useFormatter, useTranslations } from "next-intl"

import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys } from "@/lib/queries"

const KINDS = ["accounts", "disk_mb", "sites", "databases", "mailboxes", "apps"] as const

/** How much of their allowance a reseller has given to hosting accounts. */
export function AllowanceCard({ userId }: { userId: string }) {
  const t = useTranslations("allowance")
  const f = useFormatter()
  const q = useQuery({
    queryKey: keys.allowance(userId),
    queryFn: () => call(api.GET("/api/v1/users/{id}/allowance", { params: { path: { id: userId } } })),
  })
  if (!q.data) return null
  const { allowance, given } = q.data
  if (allowance.accounts === 0 && given.accounts === 0) {
    return (
      <Alert>
        <AlertDescription>{t("none")}</AlertDescription>
      </Alert>
    )
  }
  return (
    <Card role="region" aria-label={t("title")}>
      <CardHeader>
        <CardTitle>{t("title")}</CardTitle>
        <CardDescription>{t("desc")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <dl className="grid grid-cols-2 gap-4 sm:grid-cols-3">
          {KINDS.map((k) => {
            const most = allowance[k]
            // Missing only for disk: an account has no limit.
            const has = given[k]
            const full = most !== undefined && (has === undefined || has >= most)
            const value = has === undefined ? t("unlimited") : f.number(has)
            return (
              <div key={k} className="space-y-1">
                <dt className="text-muted-foreground text-xs">{t(k)}</dt>
                <dd className={cn("text-sm tabular-nums", full && "text-warning font-medium")}>
                  {most === undefined
                    ? t("no_limit", { given: value })
                    : t("given_of", { given: value, most: f.number(most) })}
                </dd>
              </div>
            )
          })}
        </dl>
        {allowance.memory_mb !== undefined ? (
          <p className="text-muted-foreground text-sm">
            {t("max_memory", { value: f.number(allowance.memory_mb) })}
          </p>
        ) : null}
        {allowance.cpu_millis !== undefined ? (
          <p className="text-muted-foreground text-sm">
            {t("max_cpu", { value: f.number(allowance.cpu_millis / 1000) })}
          </p>
        ) : null}
      </CardContent>
    </Card>
  )
}
