"use client"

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
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { LogOut, MonitorSmartphone } from "lucide-react"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { describeUserAgent } from "@/lib/format"
import { keys, type SessionItem } from "@/lib/queries"

export default function SessionsPage() {
  const t = useTranslations("sessions")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const [revoking, setRevoking] = useState<SessionItem | "others" | "selected" | null>(null)
  const [selected, setSelected] = useState<{ ids: string[]; clear: () => void } | null>(null)

  const list = useQuery({ queryKey: keys.sessions, queryFn: () => call(api.GET("/api/v1/me/sessions")) })
  const refresh = () => qc.invalidateQueries({ queryKey: keys.sessions })
  const revokeOne = (id: string) => call(api.DELETE("/api/v1/me/sessions/{id}", { params: { path: { id } } }))

  const revoke = useMutation({
    mutationFn: async (target: SessionItem | "others" | "selected") => {
      if (target === "others") return (await call(api.DELETE("/api/v1/me/sessions"))).revoked
      if (target === "selected") {
        const ids = selected?.ids ?? []
        await Promise.all(ids.map(revokeOne))
        return ids.length
      }
      await revokeOne(target.id)
      return 1
    },
    onSuccess: (n) => {
      toast.success(t("revoked", { count: n }))
      selected?.clear()
      setSelected(null)
    },
    onError: (e) => toast.error(errorMessage(e)),
    onSettled: () => {
      setRevoking(null)
      void refresh()
    },
  })

  const columns = useMemo(() => {
    const h = columnHelper<SessionItem>()
    return h.columns([
      h.accessor((r) => describeUserAgent(r.user_agent), {
        id: "device",
        header: () => t("col_device"),
        cell: (c) => (
          <span className="flex items-center gap-2">
            <MonitorSmartphone className="text-muted-foreground size-4" />
            <span className="font-medium" title={c.row.original.user_agent}>
              {c.getValue() || t("unknown_device")}
            </span>
            {c.row.original.current ? (
              <Badge className="bg-success/15 text-success">{t("this_device")}</Badge>
            ) : null}
          </span>
        ),
      }),
      h.accessor("ip", {
        header: () => t("col_ip"),
        cell: (c) => <span className="font-mono text-xs">{c.getValue()}</span>,
      }),
      h.accessor("created_at", {
        header: () => t("col_started"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} />,
      }),
      h.accessor("last_seen_at", {
        header: () => t("col_last_seen"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
      h.display({
        id: "actions",
        cell: (c) =>
          c.row.original.current ? null : (
            <Button variant="ghost" size="sm" onClick={() => setRevoking(c.row.original)}>
              <LogOut /> {t("revoke")}
            </Button>
          ),
      }),
    ])
  }, [t])

  const items = list.data?.items ?? undefined
  const others = (items ?? []).filter((s) => !s.current).length

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("title")}</CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
        <CardAction>
          <Button variant="outline" disabled={others === 0} onClick={() => setRevoking("others")}>
            {t("revoke_others")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("title")}
          columns={columns}
          data={items}
          isLoading={list.isPending}
          getRowId={(r) => r.id}
          canSelect={(r) => !r.current}
          bulkActions={(ids, clear) => (
            <Button
              size="sm"
              variant="destructive"
              onClick={() => {
                setSelected({ ids, clear })
                setRevoking("selected")
              }}
            >
              {t("revoke_selected")}
            </Button>
          )}
          empty={{ title: t("empty") }}
        />
      </CardContent>
      <ConfirmDestructive
        open={revoking !== null}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={
          revoking === "others"
            ? t("confirm_others_title")
            : revoking === "selected"
              ? t("confirm_selected_title", { count: selected?.ids.length ?? 0 })
              : t("confirm_one_title")
        }
        description={t("confirm_body")}
        actionLabel={t("revoke")}
        pending={revoke.isPending}
        onConfirm={() => revoking && revoke.mutate(revoking)}
      />
    </Card>
  )
}
