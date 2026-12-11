"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { MoreHorizontal, Package, Pencil, Plus, Trash2, TriangleAlert } from "lucide-react"
import { useFormatter, useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { AllowanceCard } from "@/components/allowance-card"
import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData, type HostingPackage } from "@/lib/queries"
import { packageSchema } from "@/lib/schemas"

const COUNTS = ["sites", "databases", "mailboxes", "apps"] as const
const RESOURCES = ["disk_mb", "memory_mb", "cpu_millis"] as const
const FIELDS = [...COUNTS, ...RESOURCES] as const

export default function PackagesPage() {
  const t = useTranslations("packages")
  const me = useMeData()
  if (me.role === "user") {
    return (
      <Alert>
        <AlertDescription>{t("admins_only")}</AlertDescription>
      </Alert>
    )
  }
  return <PackagesManager reseller={me.role === "reseller" ? me.id : null} />
}

function PackagesManager({ reseller }: { reseller: string | null }) {
  const t = useTranslations("packages")
  const f = useFormatter()
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const [editing, setEditing] = useState<HostingPackage | "new" | null>(null)
  const [removing, setRemoving] = useState<HostingPackage | null>(null)
  const [job, setJob] = useState<{ id: string; title: string } | null>(null)

  const list = useQuery({ queryKey: keys.packages, queryFn: () => call(api.GET("/api/v1/packages")) })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.packages })
    void qc.invalidateQueries({ queryKey: keys.accounts })
    if (reseller) void qc.invalidateQueries({ queryKey: keys.allowance(reseller) })
  }

  const remove = useMutation({
    mutationFn: (p: HostingPackage) =>
      call(api.DELETE("/api/v1/packages/{id}", { params: { path: { id: p.id } } })),
    onSuccess: (_, p) => {
      toast.success(t("deleted", { name: p.name }))
      refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
    onSettled: () => setRemoving(null),
  })

  const columns = useMemo(() => {
    const h = columnHelper<HostingPackage>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        cell: (c) => <span className="font-medium">{c.getValue()}</span>,
      }),
      h.accessor((r) => r.limits.disk_mb ?? Number.MAX_SAFE_INTEGER, {
        id: "disk",
        header: () => t("disk_mb"),
        cell: (c) => {
          const mb = c.row.original.limits.disk_mb
          return mb === undefined ? t("unlimited") : t("mb", { value: f.number(mb) })
        },
      }),
      ...COUNTS.map((k) =>
        h.accessor((r) => r.limits[k] ?? Number.MAX_SAFE_INTEGER, {
          id: k,
          header: () => t(k),
          cell: (c) => {
            const n = c.row.original.limits[k]
            return n === undefined ? t("server_max") : f.number(n)
          },
        }),
      ),
      h.accessor("accounts", { header: () => t("col_accounts") }),
      h.display({
        id: "actions",
        cell: (c) => {
          const p = c.row.original
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label={t("actions_for", { name: p.name })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setEditing(p)}>
                  <Pencil /> {t("edit")}
                </DropdownMenuItem>
                <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(p)}>
                  <Trash2 /> {t("delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, f])

  return (
    <div className="space-y-6">
      {reseller ? <AllowanceCard userId={reseller} /> : null}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Package className="text-muted-foreground size-4" /> {t("title")}
          </CardTitle>
          <CardDescription>{reseller ? t("subtitle_reseller") : t("subtitle")}</CardDescription>
          <CardAction>
            <Button onClick={() => setEditing("new")} data-testid="new-package">
              <Plus /> {t("new")}
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent className="space-y-4">
          {list.data && !list.data.disk_enforced ? (
            <Alert>
              <TriangleAlert />
              <AlertDescription>{t("disk_measured_only")}</AlertDescription>
            </Alert>
          ) : null}
          {list.isError ? (
            <Alert variant="destructive">
              <AlertDescription>{errorMessage(list.error)}</AlertDescription>
            </Alert>
          ) : (
            <DataTable
              label={t("title")}
              columns={columns}
              data={list.data?.items ?? undefined}
              isLoading={list.isPending}
              getRowId={(r) => r.id}
              empty={{ title: t("empty"), description: t("empty_hint") }}
            />
          )}
        </CardContent>
      </Card>

      {job ? (
        <Card>
          <CardHeader>
            <CardTitle>{t("applying")}</CardTitle>
            <CardDescription>{job.title}</CardDescription>
          </CardHeader>
          <CardContent>
            <JobProgress key={job.id} jobId={job.id} onDone={refresh} />
          </CardContent>
        </Card>
      ) : null}

      {editing ? (
        <PackageSheet
          key={editing === "new" ? "new" : editing.id}
          pkg={editing === "new" ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={(j) => {
            if (j) setJob(j)
            refresh()
          }}
        />
      ) : null}

      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("confirm_delete_title", { name: removing?.name ?? "" })}
        description={t("confirm_delete_body")}
        actionLabel={t("delete")}
        pending={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </div>
  )
}

function PackageSheet({
  pkg,
  onClose,
  onSaved,
}: {
  pkg: HostingPackage | null
  onClose: () => void
  onSaved: (job: { id: string; title: string } | null) => void
}) {
  const t = useTranslations("packages")
  const errorMessage = useErrorMessage()
  const text = (k: (typeof FIELDS)[number]) => pkg?.limits[k]?.toString() ?? ""
  const form = useForm<z.input<typeof packageSchema>>({
    resolver: zodResolver(packageSchema),
    defaultValues: {
      name: pkg?.name ?? "",
      sites: text("sites"),
      databases: text("databases"),
      mailboxes: text("mailboxes"),
      apps: text("apps"),
      disk_mb: text("disk_mb"),
      memory_mb: text("memory_mb"),
      cpu_millis: text("cpu_millis"),
    },
  })
  const save = useMutation({
    mutationFn: async ({ name, ...v }: z.output<typeof packageSchema>) => {
      // An empty field is no limit of its own, which the API takes as missing.
      const limits = Object.fromEntries(FIELDS.filter((k) => v[k] !== "").map((k) => [k, Number(v[k])]))
      const body = { name, limits }
      if (pkg) return call(api.PUT("/api/v1/packages/{id}", { params: { path: { id: pkg.id } }, body }))
      return { package: await call(api.POST("/api/v1/packages", { body })), job: undefined }
    },
    onSuccess: (r) => {
      toast.success(t("saved", { name: r.package.name }))
      onSaved(r.job ? { id: r.job.id, title: r.package.name } : null)
      onClose()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={pkg ? t("edit_title") : t("create_title")}
      description={pkg && pkg.accounts > 0 ? t("edit_desc", { count: pkg.accounts }) : t("create_desc")}
      submitLabel={pkg ? t("save") : t("create_submit")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(packageSchema.parse(v)))}
    >
      <TextField control={form.control} name="name" label={t("name")} autoComplete="off" autoFocus />
      {FIELDS.map((k) => (
        <TextField
          key={k}
          control={form.control}
          name={k}
          label={t(`${k}_label`)}
          description={t(`${k}_help`)}
          inputMode="numeric"
          autoComplete="off"
        />
      ))}
    </SideSheetForm>
  )
}
