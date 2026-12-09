"use client"

import { Badge } from "@orbiopanel/ui/components/badge"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { History } from "lucide-react"
import { useTranslations } from "next-intl"
import { useMemo } from "react"

import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { useCursorList } from "@/hooks/use-cursor-list"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { describeUserAgent } from "@/lib/format"
import { keys, type LoginItem } from "@/lib/queries"

const RESULTS = [
  "success",
  "mfa_required",
  "bad_credentials",
  "bad_mfa",
  "locked",
  "disabled",
  "rate_limited",
] as const
const METHODS = ["password", "passkey", "totp", "backup_code"] as const

export default function LoginHistoryPage() {
  const t = useTranslations("login_history")
  const list = useCursorList<LoginItem>(keys.logins, (before) =>
    call(
      api.GET("/api/v1/me/login-history", {
        params: { query: { limit: 50, ...(before ? { before } : {}) } },
      }),
    ),
  )

  const columns = useMemo(() => {
    const h = columnHelper<LoginItem>()
    return h.columns([
      h.accessor("at", {
        header: () => t("col_time"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} />,
      }),
      h.accessor("result", {
        header: () => t("col_result"),
        filterFn: "equals",
        cell: (c) => {
          const r = c.getValue()
          const ok = r === "success" || r === "mfa_required"
          return (
            <Badge variant={ok ? "outline" : "destructive"} className={ok ? "text-success" : undefined}>
              {(RESULTS as readonly string[]).includes(r) ? t(`result_${r as (typeof RESULTS)[number]}`) : r}
            </Badge>
          )
        },
      }),
      h.accessor("method", {
        header: () => t("col_method"),
        filterFn: "equals",
        cell: (c) => {
          const m = c.getValue()
          return (METHODS as readonly string[]).includes(m) ? t(`method_${m as (typeof METHODS)[number]}`) : m
        },
      }),
      h.accessor("ip", {
        header: () => t("col_ip"),
        cell: (c) => <span className="font-mono text-xs">{c.getValue()}</span>,
      }),
      h.accessor((r) => describeUserAgent(r.user_agent), { id: "device", header: () => t("col_device") }),
    ])
  }, [t])

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("title")}</CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("title")}
          columns={columns}
          data={list.items}
          isLoading={list.isPending}
          getRowId={(r) => r.id}
          pageSize={20}
          filters={[
            {
              columnId: "result",
              label: t("col_result"),
              options: RESULTS.map((r) => ({ value: r, label: t(`result_${r}`) })),
            },
            {
              columnId: "method",
              label: t("col_method"),
              options: METHODS.map((m) => ({ value: m, label: t(`method_${m}`) })),
            },
          ]}
          onLoadMore={list.hasNextPage ? () => void list.fetchNextPage() : undefined}
          loadingMore={list.isFetchingNextPage}
          empty={{ title: t("empty"), icon: <History /> }}
        />
      </CardContent>
    </Card>
  )
}
