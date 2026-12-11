"use client"

import { cn } from "@orbiopanel/ui/lib/utils"
import { useQuery } from "@tanstack/react-query"
import { useFormatter, useTranslations } from "next-intl"

import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys } from "@/lib/queries"

const KINDS = ["sites", "databases", "mailboxes", "apps"] as const

/** How much of its package a hosting account uses. */
export function AccountLimits({ accountId }: { accountId: string }) {
  const t = useTranslations("packages")
  const f = useFormatter()
  const q = useQuery({
    queryKey: keys.accountUsage(accountId),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/usage", { params: { path: { id: accountId } } })),
  })
  if (!q.data) return null
  return (
    <section aria-label={t("usage_title")} className="space-y-3 border-t pt-4">
      <p className="text-sm font-medium">
        {q.data.package ? t("usage_package", { name: q.data.package }) : t("usage_title")}
      </p>
      <dl className="grid grid-cols-2 gap-4 sm:grid-cols-4">
        {KINDS.map((k) => {
          const { used, limit } = q.data[k]
          return (
            <div key={k} className="space-y-1">
              <dt className="text-muted-foreground text-xs">{t(k)}</dt>
              <dd
                className={cn(
                  "text-sm tabular-nums",
                  used >= limit && limit > 0 && "text-warning font-medium",
                )}
              >
                {limit === 0 && used === 0
                  ? t("not_included")
                  : t("used_of", { used: f.number(used), limit: f.number(limit) })}
              </dd>
            </div>
          )
        })}
      </dl>
    </section>
  )
}
