"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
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
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { cn } from "@orbiopanel/ui/lib/utils"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  Lock,
  MoreHorizontal,
  Package,
  Pause,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Server,
  Trash2,
} from "lucide-react"
import Link from "next/link"
import { useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { AllowanceCard } from "@/components/allowance-card"
import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { SelectField, TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData, type HostingAccount } from "@/lib/queries"
import { accountCreateSchema } from "@/lib/schemas"

type Status = HostingAccount["status"]
const BUSY: Status[] = ["provisioning", "deleting"]

const statusStyle: Record<Status, string> = {
  provisioning: "bg-secondary text-secondary-foreground",
  deleting: "bg-secondary text-secondary-foreground",
  active: "bg-success/15 text-success",
  suspended: "bg-warning/15 text-warning",
  error: "bg-destructive/10 text-destructive",
}

export default function HostingAccountsPage() {
  const t = useTranslations("accounts")
  const me = useMeData()
  if (me.role === "user") {
    return (
      <Alert>
        <AlertDescription>{t("admins_only")}</AlertDescription>
      </Alert>
    )
  }
  return <AccountsManager admin={me.role === "admin"} myId={me.id} />
}

const NO_PACKAGE = "none"

type Confirm = { kind: "suspend" | "delete"; account: HostingAccount } | null
type RunningJob = { id: string; title: string } | null

function AccountsManager({ admin, myId }: { admin: boolean; myId: string }) {
  const t = useTranslations("accounts")
  const te = useTranslations("errors")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const withReauth = useReauth()
  // "New hosting account" on the Users page comes here with the owner's email.
  const owner = useSearchParams().get("owner") ?? ""
  const [creating, setCreating] = useState(owner !== "")
  const [confirm, setConfirm] = useState<Confirm>(null)
  const [job, setJob] = useState<RunningJob>(null)

  const list = useQuery({
    queryKey: keys.accounts,
    queryFn: () => call(api.GET("/api/v1/accounts")),
    // Poll while a change is running so statuses update without a reload.
    refetchInterval: (q) => ((q.state.data?.items ?? []).some((a) => BUSY.includes(a.status)) ? 3000 : false),
  })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.accounts })
    if (!admin) void qc.invalidateQueries({ queryKey: keys.allowance(myId) })
  }
  const packages = useQuery({ queryKey: keys.packages, queryFn: () => call(api.GET("/api/v1/packages")) })
  // A reseller has to choose one of their packages; nothing is chosen yet.
  const noPackage = admin ? NO_PACKAGE : ""
  const packageOptions = [
    ...(admin ? [{ value: NO_PACKAGE, label: t("no_package") }] : []),
    ...(packages.data?.items ?? []).map((p) => ({ value: p.id, label: p.name })),
  ]
  const [packaging, setPackaging] = useState<HostingAccount | null>(null)
  const onError = (e: unknown) => {
    if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
  }
  const started = (res: { account: HostingAccount; job: { id: string } }) => {
    setJob({ id: res.job.id, title: res.account.name })
    toast.success(t("started", { name: res.account.name }))
    refresh()
  }

  const form = useForm<z.input<typeof accountCreateSchema>>({
    resolver: zodResolver(accountCreateSchema),
    defaultValues: { name: "", owner_email: owner, package_id: noPackage },
  })
  const create = useMutation({
    mutationFn: (v: z.output<typeof accountCreateSchema>) =>
      call(
        api.POST("/api/v1/accounts", {
          body: {
            name: v.name,
            ...(v.owner_email ? { owner_email: v.owner_email } : {}),
            ...(v.package_id !== NO_PACKAGE ? { package_id: v.package_id } : {}),
          },
        }),
      ),
    onSuccess: (res) => {
      setCreating(false)
      form.reset({ name: "", owner_email: "", package_id: noPackage })
      started(res)
    },
    onError,
  })

  const packageForm = useForm<{ package_id: string }>({ defaultValues: { package_id: noPackage } })
  const assign = useMutation({
    mutationFn: ({ a, id }: { a: HostingAccount; id: string }) =>
      call(
        api.PUT("/api/v1/accounts/{id}/package", {
          params: { path: { id: a.id } },
          body: { package_id: id === NO_PACKAGE ? "" : id },
        }),
      ),
    onSuccess: (res) => {
      setPackaging(null)
      started(res)
      void qc.invalidateQueries({ queryKey: keys.packages })
    },
    onError,
  })
  const resetPackage = packageForm.reset

  const act = useMutation({
    mutationFn: ({ a, action }: { a: HostingAccount; action: "suspend" | "resume" | "retry" }) => {
      const params = { params: { path: { id: a.id } } }
      if (action === "suspend") return call(api.POST("/api/v1/accounts/{id}/suspend", params))
      if (action === "resume") return call(api.POST("/api/v1/accounts/{id}/resume", params))
      // Retrying a delete needs a recent sign-in confirmation, like the delete itself.
      return withReauth(() => call(api.POST("/api/v1/accounts/{id}/retry", params)))
    },
    onSuccess: started,
    onError,
    onSettled: () => setConfirm(null),
  })

  // mutate is stable across renders, so the columns below need not rebuild.
  const runAction = act.mutate

  const remove = useMutation({
    mutationFn: (a: HostingAccount) =>
      withReauth(() =>
        call(
          api.DELETE("/api/v1/accounts/{id}", {
            params: { path: { id: a.id } },
            body: { confirm: a.name },
          }),
        ),
      ),
    onSuccess: started,
    onError,
    onSettled: () => setConfirm(null),
  })

  const reconcile = useMutation({
    mutationFn: () => call(api.POST("/api/v1/system/reconcile")),
    onSuccess: (j) => setJob({ id: j.id, title: t("reconcile_title") }),
    onError,
  })

  const columns = useMemo(() => {
    const h = columnHelper<HostingAccount>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        cell: (c) => (
          <span className="flex flex-col">
            <span className="font-medium">{c.getValue()}</span>
            <span className="text-muted-foreground font-mono text-xs">
              {c.row.original.linux_user} · uid {c.row.original.linux_uid}
            </span>
          </span>
        ),
      }),
      h.accessor((r) => `${r.owner.name} ${r.owner.email}`, {
        id: "owner",
        header: () => t("col_owner"),
        cell: (c) => (
          <span className="flex flex-col">
            <span>{c.row.original.owner.name}</span>
            <span className="text-muted-foreground text-xs">{c.row.original.owner.email}</span>
          </span>
        ),
      }),
      h.accessor("status", {
        header: () => t("col_status"),
        cell: (c) => {
          const a = c.row.original
          const err = a.last_error
          return (
            <span className="flex flex-col items-start gap-1">
              <Badge className={cn(statusStyle[a.status])}>
                {BUSY.includes(a.status) ? <Spinner className="size-3" /> : null}
                {t(`status_${a.status}`)}
              </Badge>
              {a.status === "error" && err ? (
                <span className="text-destructive text-xs">
                  {t("last_error", {
                    error: te.has(err as Parameters<typeof te>[0])
                      ? te(err as Parameters<typeof te>[0])
                      : err,
                  })}
                </span>
              ) : null}
              {!admin && a.held ? <span className="text-muted-foreground text-xs">{t("held")}</span> : null}
              {admin && a.status === "suspended" && !a.held ? (
                <span className="text-muted-foreground text-xs">{t("by_reseller")}</span>
              ) : null}
            </span>
          )
        },
      }),
      h.accessor((r) => r.package_name ?? "", {
        id: "package",
        header: () => t("col_package"),
        cell: (c) =>
          c.getValue() || (
            <span className="text-muted-foreground">
              {c.row.original.own_limits ? t("own_limits") : t("no_package")}
            </span>
          ),
      }),
      h.accessor("created_at", {
        header: () => t("col_created"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
      h.display({
        id: "actions",
        cell: (c) => {
          const a = c.row.original
          if (BUSY.includes(a.status) || (!admin && a.held)) return null
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label={t("actions_for", { name: a.name })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {a.status === "error" ? (
                  <DropdownMenuItem onSelect={() => runAction({ a, action: "retry" })}>
                    <RotateCcw /> {t("retry")}
                  </DropdownMenuItem>
                ) : null}
                {a.status === "active" ? (
                  <DropdownMenuItem onSelect={() => setConfirm({ kind: "suspend", account: a })}>
                    <Pause /> {t("suspend")}
                  </DropdownMenuItem>
                ) : null}
                {admin && a.status === "suspended" && !a.held ? (
                  <DropdownMenuItem onSelect={() => runAction({ a, action: "suspend" })}>
                    <Lock /> {t("keep_suspended")}
                  </DropdownMenuItem>
                ) : null}
                {a.status === "suspended" ? (
                  <DropdownMenuItem onSelect={() => runAction({ a, action: "resume" })}>
                    <Play /> {t("resume")}
                  </DropdownMenuItem>
                ) : null}
                <DropdownMenuItem
                  onSelect={() => {
                    resetPackage({ package_id: a.package_id ?? noPackage })
                    setPackaging(a)
                  }}
                >
                  <Package /> {t("change_package")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => setConfirm({ kind: "delete", account: a })}
                >
                  <Trash2 /> {t("delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, te, runAction, resetPackage, admin, noPackage])

  const target = confirm?.account

  return (
    <div className="space-y-6">
      {admin ? null : <AllowanceCard userId={myId} />}
      {!admin && packages.data && !packages.data.items?.length ? (
        <Alert>
          <AlertDescription>
            <p>
              {t.rich("package_first", {
                link: (c) => (
                  <Link href="/settings/packages" className="underline">
                    {c}
                  </Link>
                ),
              })}
            </p>
          </AlertDescription>
        </Alert>
      ) : null}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Server className="text-muted-foreground size-4" /> {t("title")}
          </CardTitle>
          <CardDescription>{t("subtitle")}</CardDescription>
          <CardAction className="flex gap-2">
            {admin ? (
              <Button variant="outline" onClick={() => reconcile.mutate()} disabled={reconcile.isPending}>
                {reconcile.isPending ? <Spinner /> : <RefreshCw />}
                {t("reconcile")}
              </Button>
            ) : null}
            <Button onClick={() => setCreating(true)} data-testid="new-account">
              <Plus /> {t("new")}
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent>
          <DataTable
            label={t("title")}
            columns={columns}
            data={list.data?.items ?? undefined}
            isLoading={list.isPending}
            getRowId={(r) => r.id}
            empty={{ title: t("empty"), description: t("empty_hint") }}
          />
        </CardContent>
      </Card>

      {job ? (
        <Card>
          <CardHeader>
            <CardTitle>{t("last_change")}</CardTitle>
            <CardDescription>{job.title}</CardDescription>
          </CardHeader>
          <CardContent>
            <JobProgress
              key={job.id}
              jobId={job.id}
              onDone={(status) => {
                refresh()
                if (status === "succeeded") toast.success(t("done_ok"))
                else toast.error(t("done_failed"))
              }}
            />
          </CardContent>
        </Card>
      ) : null}

      <SideSheetForm
        open={creating}
        onOpenChange={setCreating}
        title={t("create_title")}
        description={t("create_desc")}
        submitLabel={t("create_submit")}
        pending={create.isPending}
        onSubmit={form.handleSubmit((v) => create.mutate(accountCreateSchema.parse(v)))}
      >
        <TextField
          control={form.control}
          name="name"
          label={t("name_label")}
          description={t("name_help")}
          autoComplete="off"
          autoFocus
        />
        <TextField
          control={form.control}
          name="owner_email"
          type="email"
          label={t("owner_label")}
          description={admin ? t("owner_help") : t("owner_help_reseller")}
          autoComplete="off"
        />
        <SelectField
          control={form.control}
          name="package_id"
          label={t("package_label")}
          description={admin ? t("package_help") : t("package_help_reseller")}
          options={packageOptions}
        />
      </SideSheetForm>

      <SideSheetForm
        open={packaging !== null}
        onOpenChange={(o) => !o && setPackaging(null)}
        title={t("package_title", { name: packaging?.name ?? "" })}
        description={t("package_desc")}
        submitLabel={t("package_save")}
        pending={assign.isPending}
        onSubmit={packageForm.handleSubmit(
          (v) => packaging && assign.mutate({ a: packaging, id: v.package_id }),
        )}
      >
        <SelectField
          control={packageForm.control}
          name="package_id"
          label={t("package_label")}
          options={packageOptions}
        />
      </SideSheetForm>

      <ConfirmDestructive
        open={confirm?.kind === "suspend"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={t("confirm_suspend_title", { name: target?.name ?? "" })}
        description={t("confirm_suspend_body")}
        actionLabel={t("suspend")}
        pending={act.isPending}
        onConfirm={() => target && act.mutate({ a: target, action: "suspend" })}
      />
      <ConfirmDestructive
        open={confirm?.kind === "delete"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={t("confirm_delete_title", { name: target?.name ?? "" })}
        description={t("confirm_delete_body")}
        confirmText={target?.name}
        actionLabel={t("delete")}
        pending={remove.isPending}
        onConfirm={() => target && remove.mutate(target)}
      />
    </div>
  )
}
