"use client"

import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import { Badge } from "@orbiopanel/ui/components/badge"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ShieldAlert, ShieldCheck } from "lucide-react"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type CrowdSecDecision } from "@/lib/queries"

// CrowdSec's decisions: addresses its scenarios (or someone with cscli)
// banned. Admins only; lifting one lets the address through again.
export function CrowdSecCard() {
  const t = useTranslations("security_centre")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const [lifting, setLifting] = useState<CrowdSecDecision | null>(null)
  const query = useQuery({
    queryKey: keys.crowdsec,
    queryFn: () => call(api.GET("/api/v1/security/crowdsec")),
  })
  const lift = useMutation({
    mutationFn: (d: CrowdSecDecision) =>
      call(
        api.DELETE("/api/v1/security/crowdsec/decisions/{id}", { params: { path: { id: String(d.id) } } }),
      ),
    onSuccess: () => {
      toast.success(t("decision_lifted"))
      setLifting(null)
      void qc.invalidateQueries({ queryKey: keys.crowdsec })
      void qc.invalidateQueries({ queryKey: keys.securityOverview })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const columns = useMemo(() => {
    const h = columnHelper<CrowdSecDecision>()
    return h.columns([
      h.accessor("value", {
        header: () => t("col_address"),
        cell: (c) => <span className="font-mono text-sm">{c.getValue()}</span>,
      }),
      h.accessor("type", {
        header: () => t("col_decision"),
        cell: (c) => <Badge variant="secondary">{c.getValue()}</Badge>,
      }),
      h.accessor("scenario", {
        header: () => t("col_reason"),
        cell: (c) => <span className="break-all">{c.getValue()}</span>,
      }),
      h.accessor("origin", { header: () => t("col_origin") }),
      h.accessor("expires_at", {
        header: () => t("col_expires"),
        cell: (c) => <DateTime value={c.getValue()} />,
      }),
      h.display({
        id: "actions",
        cell: (c) => (
          <div className="flex justify-end">
            <Button
              variant="outline"
              size="sm"
              onClick={() => setLifting(c.row.original)}
              aria-label={t("lift_decision", { address: c.row.original.value })}
            >
              {t("lift")}
            </Button>
          </div>
        ),
      }),
    ])
  }, [t])

  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("crowdsec_title")}</h2>
        </CardTitle>
        <CardDescription>{t("crowdsec_desc")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {!query.data ? (
          <Skeleton className="h-32 w-full" />
        ) : !query.data.available ? (
          <Alert>
            <ShieldAlert />
            <AlertTitle>{t("crowdsec_off_title")}</AlertTitle>
            <AlertDescription>{t("crowdsec_off_desc")}</AlertDescription>
          </Alert>
        ) : (
          <>
            {query.data.bouncers === 0 ? (
              <Alert>
                <ShieldAlert />
                <AlertTitle>{t("no_bouncer_title")}</AlertTitle>
                <AlertDescription>{t("no_bouncer_desc")}</AlertDescription>
              </Alert>
            ) : null}
            {query.data.truncated ? (
              <p className="text-muted-foreground text-sm">{t("decisions_truncated")}</p>
            ) : null}
            <DataTable
              label={t("decisions_label")}
              columns={columns}
              data={query.data.decisions ?? []}
              getRowId={(d) => String(d.id)}
              isLoading={false}
              empty={{
                title: t("decisions_empty_title"),
                description: t("decisions_empty_desc"),
                icon: <ShieldCheck />,
              }}
            />
          </>
        )}
      </CardContent>
      <ConfirmDestructive
        open={lifting !== null}
        onOpenChange={(o) => !o && setLifting(null)}
        title={t("lift_title")}
        description={t("lift_desc", { address: lifting?.value ?? "" })}
        actionLabel={t("lift")}
        pending={lift.isPending}
        onConfirm={() => lifting && lift.mutate(lifting)}
      />
    </Card>
  )
}
