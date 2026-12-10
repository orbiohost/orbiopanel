"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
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
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Field, FieldDescription, FieldLabel } from "@orbiopanel/ui/components/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { AppWindow, Info, MoreHorizontal, Plus } from "lucide-react"
import Link from "next/link"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useId, useMemo, useState } from "react"
import { Controller, useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type App, type AppPreset, type HostingAccount, type AppRuntime } from "@/lib/queries"
import { appSchema } from "@/lib/schemas"

function readOnly(a: HostingAccount): boolean {
  return a.status === "suspended" || a.desired_status === "suspended"
}

export function AppsView() {
  const t = useTranslations("apps")
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const params = useSearchParams()
  const router = useRouter()
  const pathname = usePathname()
  const accounts = useQuery({ queryKey: keys.accounts, queryFn: () => call(api.GET("/api/v1/accounts")) })
  const usable = useMemo(
    () =>
      (accounts.data?.items ?? []).filter((a) => a.desired_status !== "deleted" && a.status !== "deleting"),
    [accounts.data],
  )
  const account = usable.find((a) => a.id === params.get("account")) ?? usable[0]

  return (
    <>
      <PageHeader title={tn("apps")} description={td("apps")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <AppWindow />
              </EmptyMedia>
              <EmptyTitle>{t("no_accounts_title")}</EmptyTitle>
              <EmptyDescription>{t("no_accounts_desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : account ? (
        <>
          {usable.length > 1 ? (
            <div className="mb-4 flex justify-end">
              <Select value={account.id} onValueChange={(id) => router.push(`${pathname}?account=${id}`)}>
                <SelectTrigger className="w-56" aria-label={t("account_label")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {usable.map((a) => (
                    <SelectItem key={a.id} value={a.id}>
                      {a.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          ) : null}
          <AccountApps key={account.id} account={account} />
        </>
      ) : null}
    </>
  )
}

type Dialog = { kind: "new" } | { kind: "edit" | "delete"; app: App }

function AccountApps({ account }: { account: HostingAccount }) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const refresh = () => qc.invalidateQueries({ queryKey: keys.apps(account.id) })

  const apps = useQuery({
    queryKey: keys.apps(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/apps", { params: { path: { id: account.id } } })),
  })
  const presets = useQuery({
    queryKey: keys.appPresets,
    queryFn: () => call(api.GET("/api/v1/apps/presets")),
  })
  // Runtimes with at least one version: the ones this server can run.
  const runtimes = (presets.data?.runtimes ?? []).filter((r) => r.versions && r.versions.length > 0)
  const off = presets.isSuccess && runtimes.length === 0
  const items = apps.data?.items ?? []
  const atLimit = apps.isSuccess && items.length >= apps.data.limit

  const remove = useMutation({
    mutationFn: (app: App) => call(api.DELETE("/api/v1/apps/{id}", { params: { path: { id: app.id } } })),
    onSuccess: () => {
      toast.success(t("deleted"))
      setDialog(null)
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const columns = useMemo(() => {
    const h = columnHelper<App>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        cell: (c) => (
          <Link href={`/apps/${c.row.original.id}`} className="font-medium hover:underline">
            {c.getValue()}
          </Link>
        ),
      }),
      h.accessor((r) => `${r.runtime} ${r.runtime_version}`, {
        id: "runtime",
        header: () => t("col_runtime"),
        cell: (c) => (
          <Badge variant="outline">
            {runtimeVersion(t, c.row.original.runtime, c.row.original.runtime_version)}
          </Badge>
        ),
      }),
      h.accessor("git_url", {
        header: () => t("col_repository"),
        cell: (c) => (
          <div className="flex min-w-0 flex-col gap-0.5">
            <code className="truncate font-mono text-sm" title={c.getValue()}>
              {c.getValue().replace(/^https:\/\//, "")}
            </code>
            <span className="text-muted-foreground text-xs">
              {t("branch", { branch: c.row.original.git_branch })}
            </span>
          </div>
        ),
      }),
      h.accessor("status", {
        header: () => t("col_status"),
        cell: (c) => <AppStatus status={c.getValue()} />,
      }),
      h.accessor("created_at", {
        header: () => t("col_created"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
      h.display({
        id: "actions",
        header: () => <span className="sr-only">{t("col_actions")}</span>,
        cell: (c) => {
          const app = c.row.original
          if (ro) return null
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label={t("actions_for", { name: app.name })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setDialog({ kind: "edit", app })}>
                  {t("edit")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onSelect={() => setDialog({ kind: "delete", app })}>
                  {t("delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, ro])

  return (
    <div className="flex flex-col gap-6">
      {ro ? (
        <p className="text-muted-foreground text-sm" role="status">
          {t("suspended_read_only")}
        </p>
      ) : null}
      {off ? (
        <Alert>
          <Info />
          <AlertTitle>{t("off_title")}</AlertTitle>
          <AlertDescription>{t("off_desc")}</AlertDescription>
        </Alert>
      ) : null}
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("title")}</h2>
          </CardTitle>
          <CardDescription>
            {apps.isSuccess ? t("count", { count: items.length, limit: apps.data.limit }) : t("desc")}
          </CardDescription>
          {!ro ? (
            <CardAction>
              <Button
                onClick={() => setDialog({ kind: "new" })}
                disabled={!apps.isSuccess || !presets.isSuccess || off || atLimit}
                data-testid="new-app"
              >
                <Plus /> {t("new_app")}
              </Button>
            </CardAction>
          ) : null}
        </CardHeader>
        <CardContent>
          {apps.isError ? (
            <Alert variant="destructive" className="mb-4">
              <AlertDescription>{errorMessage(apps.error)}</AlertDescription>
            </Alert>
          ) : null}
          <DataTable
            label={t("title")}
            columns={columns}
            data={apps.isError ? [] : (apps.data?.items ?? undefined)}
            isLoading={apps.isPending}
            getRowId={(r) => r.id}
            empty={{ title: t("empty"), description: t("empty_hint") }}
          />
        </CardContent>
      </Card>

      {(dialog?.kind === "new" || dialog?.kind === "edit") && presets.isSuccess ? (
        <AppSheet
          account={account}
          app={dialog.kind === "edit" ? dialog.app : undefined}
          presets={presets.data.presets ?? []}
          runtimes={runtimes}
          onClose={() => setDialog(null)}
          onSaved={() => void refresh()}
        />
      ) : null}
      <ConfirmDestructive
        open={dialog?.kind === "delete"}
        onOpenChange={(o) => !o && setDialog(null)}
        title={t("delete_title")}
        description={t("delete_desc", { name: dialog?.kind === "delete" ? dialog.app.name : "" })}
        confirmText={dialog?.kind === "delete" ? dialog.app.name : undefined}
        actionLabel={t("delete")}
        pending={remove.isPending}
        onConfirm={() => dialog?.kind === "delete" && remove.mutate(dialog.app)}
      />
    </div>
  )
}

export function AppStatus({ status }: { status: App["status"] }) {
  const t = useTranslations("apps")
  switch (status) {
    case "running":
      return <Badge variant="secondary">{t("status_running")}</Badge>
    case "failed":
      return <Badge variant="destructive">{t("status_failed")}</Badge>
    case "deploying":
      return <Badge variant="outline">{t("status_deploying")}</Badge>
    case "stopped":
      return <Badge variant="outline">{t("status_stopped")}</Badge>
    default:
      return <Badge variant="outline">{t("status_new")}</Badge>
  }
}

type FormValues = z.input<typeof appSchema>

function AppSheet({
  account,
  app,
  presets: allPresets,
  runtimes,
  onClose,
  onSaved,
}: {
  account: HostingAccount
  app?: App
  presets: AppPreset[]
  runtimes: AppRuntime[]
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const runtimeId = useId()
  const versionId = useId()
  const presetId = useId()
  // The runtime is chosen once, when the app is added.
  const [runtime, setRuntime] = useState<AppRuntime["runtime"]>(
    app?.runtime ?? runtimes[0]?.runtime ?? "node",
  )
  const presets = allPresets.filter((p) => p.runtime === runtime)
  const versionsOf = (rt: string) => runtimes.find((r) => r.runtime === rt)?.versions ?? []
  // An existing app keeps its version listed even if this server dropped it.
  const versions = [...new Set([...versionsOf(runtime), ...(app ? [app.runtime_version] : [])])]
  const first = presets[0]
  // The newest version this server offers is the default for a new app.
  const newest = versions.at(-1) ?? ""
  const form = useForm<FormValues>({
    resolver: zodResolver(appSchema),
    defaultValues: {
      name: app?.name ?? "",
      runtime_version: app?.runtime_version ?? newest,
      preset: app?.preset ?? first?.key ?? "",
      git_url: app?.git_url ?? "",
      git_branch: app?.git_branch ?? "main",
      build_cmd: app?.build_cmd ?? first?.build_cmd ?? "",
      release_cmd: app?.release_cmd ?? first?.release_cmd ?? "",
      start_cmd: app?.start_cmd ?? first?.start_cmd ?? "",
      health_path: app?.health_path ?? first?.health_path ?? "/",
    },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof appSchema>) => {
      const body = { ...v, health_path: v.health_path || "/" }
      if (app) {
        const rest = {
          runtime_version: body.runtime_version,
          preset: body.preset,
          git_url: body.git_url,
          git_branch: body.git_branch,
          build_cmd: body.build_cmd,
          release_cmd: body.release_cmd,
          start_cmd: body.start_cmd,
          health_path: body.health_path,
        }
        return call(api.PUT("/api/v1/apps/{id}", { params: { path: { id: app.id } }, body: rest }))
      }
      return call(
        api.POST("/api/v1/accounts/{id}/apps", {
          params: { path: { id: account.id } },
          body: { ...body, runtime },
        }),
      )
    },
    onSuccess: () => {
      toast.success(app ? t("saved") : t("created"))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const applyPreset = (key: string, list = presets) => {
    const p = list.find((x) => x.key === key)
    if (!p) return
    form.setValue("build_cmd", p.build_cmd, { shouldValidate: true })
    form.setValue("release_cmd", p.release_cmd, { shouldValidate: true })
    form.setValue("start_cmd", p.start_cmd, { shouldValidate: true })
    form.setValue("health_path", p.health_path, { shouldValidate: true })
  }

  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={app ? t("sheet_edit_title", { name: app.name }) : t("sheet_new_title")}
      description={app ? t("sheet_edit_desc") : t("sheet_new_desc")}
      submitLabel={app ? t("save") : t("create")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(appSchema.parse(v)))}
    >
      {app ? null : (
        <TextField
          control={form.control}
          name="name"
          label={t("name_label")}
          description={t("name_help")}
          placeholder="shop-api"
          autoComplete="off"
          autoFocus
        />
      )}
      {app ? null : (
        <Field>
          <FieldLabel htmlFor={runtimeId}>{t("runtime_label")}</FieldLabel>
          <Select
            value={runtime}
            onValueChange={(v) => {
              const rt = v as AppRuntime["runtime"]
              setRuntime(rt)
              // A new runtime: its newest version and its first preset.
              const list = allPresets.filter((p) => p.runtime === rt)
              form.setValue("runtime_version", versionsOf(rt).at(-1) ?? "", { shouldValidate: true })
              form.setValue("preset", list[0]?.key ?? "", { shouldValidate: true })
              applyPreset(list[0]?.key ?? "", list)
            }}
          >
            <SelectTrigger id={runtimeId} className="w-full" data-testid="app-runtime">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {runtimes.map((r) => (
                <SelectItem key={r.runtime} value={r.runtime}>
                  {r.runtime === "python"
                    ? t("runtime_python")
                    : r.runtime === "ruby"
                      ? t("runtime_ruby")
                      : t("runtime_node")}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <FieldDescription>{t("runtime_help")}</FieldDescription>
        </Field>
      )}
      <Controller
        control={form.control}
        name="runtime_version"
        render={({ field }) => (
          <Field>
            <FieldLabel htmlFor={versionId}>{t("version_label")}</FieldLabel>
            <Select value={field.value} onValueChange={field.onChange}>
              <SelectTrigger id={versionId} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {versions.map((v) => (
                  <SelectItem key={v} value={v}>
                    {runtimeVersion(t, runtime, v)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )}
      />
      <Controller
        control={form.control}
        name="preset"
        render={({ field }) => (
          <Field>
            <FieldLabel htmlFor={presetId}>{t("preset_label")}</FieldLabel>
            <Select
              value={field.value}
              onValueChange={(v) => {
                field.onChange(v)
                applyPreset(v)
              }}
            >
              <SelectTrigger id={presetId} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {presets.map((p) => (
                  <SelectItem key={`${p.runtime}-${p.key}`} value={p.key}>
                    {presetLabel(t, p.key)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <FieldDescription>{t("preset_help")}</FieldDescription>
          </Field>
        )}
      />
      <TextField
        control={form.control}
        name="git_url"
        label={t("git_url_label")}
        description={t("git_url_help")}
        placeholder="https://github.com/acme/shop-api.git"
        autoComplete="off"
        inputMode="url"
      />
      <TextField control={form.control} name="git_branch" label={t("git_branch_label")} autoComplete="off" />
      <TextField
        control={form.control}
        name="build_cmd"
        label={t("build_cmd_label")}
        description={t("build_cmd_help")}
        autoComplete="off"
      />
      <TextField
        control={form.control}
        name="release_cmd"
        label={t("release_cmd_label")}
        description={t("release_cmd_help")}
        autoComplete="off"
      />
      <TextField
        control={form.control}
        name="start_cmd"
        label={t("start_cmd_label")}
        description={t("start_cmd_help")}
        autoComplete="off"
      />
      <TextField
        control={form.control}
        name="health_path"
        label={t("health_path_label")}
        description={t("health_path_help")}
        placeholder="/"
        autoComplete="off"
      />
    </SideSheetForm>
  )
}

function presetLabel(t: ReturnType<typeof useTranslations<"apps">>, key: string): string {
  switch (key) {
    case "node-npm":
      return t("preset_node_npm")
    case "node-pnpm":
      return t("preset_node_pnpm")
    case "node-yarn":
      return t("preset_node_yarn")
    case "python-gunicorn":
      return t("preset_python_gunicorn")
    case "python-uvicorn":
      return t("preset_python_uvicorn")
    case "django":
      return t("preset_django")
    case "ruby-rack":
      return t("preset_ruby_rack")
    case "rails":
      return t("preset_rails")
    default:
      return t("preset_custom")
  }
}

/** "Node.js 24", "Python 3.13", "Ruby 3.4". */
export function runtimeVersion(
  t: ReturnType<typeof useTranslations<"apps">>,
  runtime: string,
  version: string,
): string {
  if (runtime === "python") return t("python_version", { version })
  if (runtime === "ruby") return t("ruby_version", { version })
  return t("node_version", { version })
}
