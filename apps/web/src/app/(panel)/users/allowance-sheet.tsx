"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useTranslations } from "next-intl"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type Allowance, type PanelUser } from "@/lib/queries"
import { allowanceSchema } from "@/lib/schemas"

const TOTALS = ["disk_mb", "sites", "databases", "mailboxes", "apps", "memory_mb", "cpu_millis"] as const

/** What a reseller may give out to hosting accounts. */
export function AllowanceSheet({ user, onClose }: { user: PanelUser; onClose: () => void }) {
  const q = useQuery({
    queryKey: keys.allowance(user.id),
    queryFn: () => call(api.GET("/api/v1/users/{id}/allowance", { params: { path: { id: user.id } } })),
    // The form starts from what is stored now, not from an earlier visit.
    gcTime: 0,
  })
  if (!q.data) return null
  return <AllowanceForm user={user} allowance={q.data.allowance} onClose={onClose} />
}

function AllowanceForm({
  user,
  allowance,
  onClose,
}: {
  user: PanelUser
  allowance: Allowance
  onClose: () => void
}) {
  const t = useTranslations("allowance")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const text = (k: (typeof TOTALS)[number]) => allowance[k]?.toString() ?? ""
  const form = useForm<z.input<typeof allowanceSchema>>({
    resolver: zodResolver(allowanceSchema),
    defaultValues: {
      accounts: allowance.accounts.toString(),
      disk_mb: text("disk_mb"),
      sites: text("sites"),
      databases: text("databases"),
      mailboxes: text("mailboxes"),
      apps: text("apps"),
      memory_mb: text("memory_mb"),
      cpu_millis: text("cpu_millis"),
    },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof allowanceSchema>) =>
      call(
        api.PUT("/api/v1/users/{id}/allowance", {
          params: { path: { id: user.id } },
          body: {
            accounts: Number(v.accounts),
            ...Object.fromEntries(TOTALS.filter((k) => v[k] !== "").map((k) => [k, Number(v[k])])),
          },
        }),
      ),
    onSuccess: () => {
      toast.success(t("saved", { name: user.name }))
      void qc.invalidateQueries({ queryKey: keys.allowance(user.id) })
      onClose()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("edit_title", { name: user.name })}
      description={t("edit_desc")}
      submitLabel={t("save")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(allowanceSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="accounts"
        label={t("accounts")}
        description={t("accounts_help")}
        inputMode="numeric"
        autoComplete="off"
        autoFocus
      />
      {TOTALS.map((k) => (
        <TextField
          key={k}
          control={form.control}
          name={k}
          label={t(`${k}_label`)}
          description={k === "memory_mb" || k === "cpu_millis" ? t(`${k}_help`) : undefined}
          inputMode="numeric"
          autoComplete="off"
        />
      ))}
    </SideSheetForm>
  )
}
