"use client"

import { Badge } from "@orbiopanel/ui/components/badge"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { Activity } from "lucide-react"
import { useTranslations } from "next-intl"
import { useMemo } from "react"

import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { useActionLabel } from "@/hooks/use-action-label"
import { useCursorList } from "@/hooks/use-cursor-list"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type ActivityItem } from "@/lib/queries"

export default function ActivityPage() {
  const t = useTranslations("activity")
  const label = useActionLabel()
  const list = useCursorList<ActivityItem>(keys.activity, (before) =>
    call(api.GET("/api/v1/me/activity", { params: { query: { limit: 50, ...(before ? { before } : {}) } } })),
  )

  const columns = useMemo(() => {
    const h = columnHelper<ActivityItem>()
    return h.columns([
      h.accessor("at", {
        header: () => t("col_time"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} />,
      }),
      h.accessor((r) => label(r.action), { id: "action", header: () => t("col_action") }),
      h.accessor("result", {
        header: () => t("col_result"),
        filterFn: "equals",
        cell: (c) => {
          const r = c.getValue()
          return (
            <Badge
              variant={r === "success" ? "outline" : "destructive"}
              className={r === "success" ? "text-success" : undefined}
            >
              {r === "success" || r === "denied" || r === "error" ? t(`result_${r}`) : r}
            </Badge>
          )
        },
      }),
      h.accessor(
        (r) => (r.target_type ? `${r.target_type}${r.target_id ? ` ${r.target_id.slice(0, 8)}` : ""}` : ""),
        {
          id: "target",
          header: () => t("col_target"),
          cell: (c) => <span className="text-muted-foreground font-mono text-xs">{c.getValue()}</span>,
        },
      ),
      h.accessor("ip", {
        header: () => t("col_ip"),
        cell: (c) => <span className="font-mono text-xs">{c.getValue()}</span>,
      }),
    ])
  }, [t, label])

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
          getRowId={(r) => String(r.id)}
          pageSize={20}
          filters={[
            {
              columnId: "result",
              label: t("col_result"),
              options: (["success", "denied", "error"] as const).map((r) => ({
                value: r,
                label: t(`result_${r}`),
              })),
            },
          ]}
          onLoadMore={list.hasNextPage ? () => void list.fetchNextPage() : undefined}
          loadingMore={list.isFetchingNextPage}
          empty={{ title: t("empty"), icon: <Activity /> }}
        />
      </CardContent>
    </Card>
  )
}
