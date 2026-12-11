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
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Label } from "@orbiopanel/ui/components/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Archive, ArrowUp, Database, File, Folder, History, Play } from "lucide-react"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useLocale, useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { CheckboxField, TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { PageHeader } from "@/components/page-header"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { useStoredError } from "@/hooks/use-stored-error"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { formatBytes } from "@/lib/format"
import { keys, useMeData, type BackupSettings, type BackupSnapshot, type HostingAccount } from "@/lib/queries"
import { backupSettingsSchema } from "@/lib/schemas"

import { DestinationCard, ElsewhereNote, RestoreDatabaseDialog } from "./backups-extras"

function readOnly(a: HostingAccount): boolean {
  return a.status === "suspended" || a.desired_status === "suspended"
}

export function BackupsView() {
  const t = useTranslations("backups")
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
  const me = useMeData()

  return (
    <>
      <PageHeader title={tn("backups")} description={td("backups")} />
      {me.role === "admin" ? (
        <div className="mb-4">
          <DestinationCard />
        </div>
      ) : null}
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Archive />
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
              <Select
                value={account.id}
                onValueChange={(id) =>
                  router.push(`${pathname}?${new URLSearchParams({ account: id }).toString()}`)
                }
              >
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
          <AccountBackups key={account.id} account={account} />
        </>
      ) : (
        <Skeleton className="h-64 w-full" />
      )}
    </>
  )
}

function AccountBackups({ account }: { account: HostingAccount }) {
  const t = useTranslations("backups")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [job, setJob] = useState<{ id: string; title: string } | null>(null)
  const [browsing, setBrowsing] = useState<BackupSnapshot | null>(null)
  const [restoringDB, setRestoringDB] = useState<BackupSnapshot | null>(null)
  const query = useQuery({
    queryKey: keys.backups(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/backups", { params: { path: { id: account.id } } })),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: keys.backups(account.id) })
  const run = useMutation({
    mutationFn: () =>
      call(api.POST("/api/v1/accounts/{id}/backups/run", { params: { path: { id: account.id } } })),
    onSuccess: (r) => {
      setJob({ id: r.job.id, title: t("job_backup") })
      toast.success(t("backup_started"))
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const settings = query.data?.settings
  const off = settings ? !settings.available : false

  const columns = useMemo(() => {
    const h = columnHelper<BackupSnapshot>()
    return h.columns([
      h.accessor("created_at", {
        header: () => t("col_taken"),
        cell: (c) => <DateTime value={c.getValue()} />,
      }),
      h.accessor("trigger", {
        header: () => t("col_trigger"),
        cell: (c) => <Badge variant="secondary">{t(`trigger_${c.getValue()}`)}</Badge>,
      }),
      h.accessor("files", { header: () => t("col_files") }),
      h.accessor("total_bytes", {
        header: () => t("col_size"),
        cell: (c) => formatBytes(c.getValue(), locale),
      }),
      h.accessor("added_bytes", {
        header: () => t("col_added"),
        cell: (c) => formatBytes(c.getValue(), locale),
      }),
      h.accessor((s) => (s.databases ?? []).join(", "), {
        id: "databases",
        header: () => t("col_databases"),
        cell: (c) => c.getValue() || "–",
      }),
      h.display({
        id: "actions",
        cell: (c) => (
          <div className="flex justify-end gap-2">
            {(c.row.original.databases ?? []).length > 0 ? (
              <Button
                variant="outline"
                size="sm"
                disabled={off || ro}
                onClick={() => setRestoringDB(c.row.original)}
                data-testid="restore-database"
              >
                <Database /> {t("db_restore")}
              </Button>
            ) : null}
            <Button
              variant="outline"
              size="sm"
              disabled={off}
              onClick={() => setBrowsing(c.row.original)}
              data-testid="browse-snapshot"
            >
              <History /> {t("browse")}
            </Button>
          </div>
        ),
      }),
    ])
  }, [t, locale, off, ro])

  if (!query.data) return <Skeleton className="h-64 w-full" />
  const s = query.data.settings

  return (
    <div className="space-y-4">
      {off ? (
        <Alert>
          <Archive />
          <AlertTitle>{t("off_title")}</AlertTitle>
          <AlertDescription>{t("off_desc")}</AlertDescription>
        </Alert>
      ) : null}
      <ElsewhereNote count={s.elsewhere} />
      <div className="grid gap-4 lg:grid-cols-2">
        <StatusCard
          settings={s}
          disabled={off || ro || run.isPending || s.running}
          onRun={() => run.mutate()}
        />
        <SettingsCard
          key={`${s.run_time}-${String(s.enabled)}-${s.keep_daily}-${s.keep_weekly}-${s.keep_monthly}`}
          account={account}
          settings={s}
          readOnly={ro}
        />
      </div>
      {job ? (
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{job.title}</h2>
            </CardTitle>
            <CardAction>
              <Button variant="ghost" size="sm" onClick={() => setJob(null)}>
                {t("hide")}
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent>
            <JobProgress
              key={job.id}
              jobId={job.id}
              onDone={(status) => {
                void refresh()
                if (status === "succeeded") toast.success(t("job_done"))
                else toast.error(t("job_failed"))
              }}
            />
          </CardContent>
        </Card>
      ) : null}
      <DataTable
        label={t("snapshots_label")}
        columns={columns}
        data={query.data.snapshots ?? []}
        getRowId={(x) => x.id}
        isLoading={false}
        empty={{ title: t("empty_title"), description: t("empty_desc"), icon: <Archive /> }}
      />
      {restoringDB ? (
        <RestoreDatabaseDialog
          snapshot={restoringDB}
          accountName={account.name}
          onClose={() => setRestoringDB(null)}
          onStarted={(id) => {
            setRestoringDB(null)
            setJob({ id, title: t("job_db_restore") })
          }}
        />
      ) : null}
      {browsing ? (
        <BrowseDialog
          snapshot={browsing}
          readOnly={ro}
          onClose={() => setBrowsing(null)}
          onStarted={(id) => {
            setBrowsing(null)
            setJob({ id, title: t("job_restore") })
          }}
        />
      ) : null}
    </div>
  )
}

function StatusCard({
  settings,
  disabled,
  onRun,
}: {
  settings: BackupSettings
  disabled: boolean
  onRun: () => void
}) {
  const t = useTranslations("backups")
  const errorText = useStoredError()
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("status_title")}</h2>
        </CardTitle>
        <CardDescription>{t("status_desc")}</CardDescription>
        <CardAction>
          <Button onClick={onRun} disabled={disabled} data-testid="backup-now">
            <Play /> {t("backup_now")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-2 text-sm">
        <div className="flex items-center gap-2">
          <span className="text-muted-foreground">{t("last_backup")}</span>
          {settings.running ? (
            <Badge>{t("running")}</Badge>
          ) : settings.last_finished_at ? (
            <>
              <DateTime value={settings.last_finished_at} relative />
              <Badge variant={settings.last_status === "failed" ? "destructive" : "secondary"}>
                {settings.last_status === "failed" ? t("status_failed") : t("status_ok")}
              </Badge>
            </>
          ) : (
            <span>{t("never")}</span>
          )}
        </div>
        {settings.last_status === "failed" && settings.last_error ? (
          <p className="text-destructive">{errorText(settings.last_error)}</p>
        ) : null}
        <p className="text-muted-foreground">
          {settings.enabled ? t("schedule_on", { time: settings.run_time }) : t("schedule_off")}
        </p>
      </CardContent>
    </Card>
  )
}

function SettingsCard({
  account,
  settings,
  readOnly: ro,
}: {
  account: HostingAccount
  settings: BackupSettings
  readOnly: boolean
}) {
  const t = useTranslations("backups")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const form = useForm<z.input<typeof backupSettingsSchema>>({
    resolver: zodResolver(backupSettingsSchema),
    defaultValues: {
      enabled: settings.enabled,
      run_time: settings.run_time,
      keep_daily: String(settings.keep_daily),
      keep_weekly: String(settings.keep_weekly),
      keep_monthly: String(settings.keep_monthly),
    },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof backupSettingsSchema>) =>
      call(
        api.PUT("/api/v1/accounts/{id}/backups", {
          params: { path: { id: account.id } },
          body: {
            enabled: v.enabled,
            run_time: v.run_time,
            keep_daily: Number(v.keep_daily),
            keep_weekly: Number(v.keep_weekly),
            keep_monthly: Number(v.keep_monthly),
          },
        }),
      ),
    onSuccess: (d) => {
      toast.success(t("saved"))
      qc.setQueryData(keys.backups(account.id), d)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("settings_title")}</h2>
        </CardTitle>
        <CardDescription>{t("settings_desc")}</CardDescription>
      </CardHeader>
      <CardContent>
        <form
          noValidate
          className="space-y-4"
          onSubmit={form.handleSubmit((v) => save.mutate(backupSettingsSchema.parse(v)))}
        >
          <CheckboxField control={form.control} name="enabled" label={t("enabled_label")} />
          <TextField
            control={form.control}
            name="run_time"
            placeholder="03:30"
            inputMode="numeric"
            label={t("run_time_label")}
            description={t("run_time_help")}
          />
          <div className="grid grid-cols-3 gap-3">
            <TextField control={form.control} name="keep_daily" inputMode="numeric" label={t("keep_daily")} />
            <TextField
              control={form.control}
              name="keep_weekly"
              inputMode="numeric"
              label={t("keep_weekly")}
            />
            <TextField
              control={form.control}
              name="keep_monthly"
              inputMode="numeric"
              label={t("keep_monthly")}
            />
          </div>
          <Button type="submit" disabled={ro || save.isPending} data-testid="save-backups">
            {t("save")}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}

function BrowseDialog({
  snapshot,
  readOnly: ro,
  onClose,
  onStarted,
}: {
  snapshot: BackupSnapshot
  readOnly: boolean
  onClose: () => void
  onStarted: (jobId: string) => void
}) {
  const t = useTranslations("backups")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const [path, setPath] = useState("")
  const [target, setTarget] = useState<string | null>(null)
  const [mode, setMode] = useState<"copy" | "overwrite">("copy")
  const pick = (p: string) => {
    setTarget(p)
    setMode("copy")
  }
  const files = useQuery({
    queryKey: ["backups", "files", snapshot.id, path],
    queryFn: () =>
      call(api.GET("/api/v1/backups/{id}/files", { params: { path: { id: snapshot.id }, query: { path } } })),
  })
  const restore = useMutation({
    mutationFn: ({ p, overwrite }: { p: string; overwrite: boolean }) => {
      const send = () =>
        call(
          api.POST("/api/v1/backups/{id}/restore", {
            params: { path: { id: snapshot.id } },
            body: { path: p, overwrite },
          }),
        )
      return overwrite ? withReauth(send) : send()
    },
    onSuccess: (r) => {
      toast.success(t("restore_started"))
      onStarted(r.job.id)
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })
  const join = (name: string) => (path ? `${path}/${name}` : name)
  const up = path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : ""

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("browse_title")}</DialogTitle>
          <DialogDescription>
            {t("browse_desc", { id: snapshot.snapshot_id.slice(0, 8) })}{" "}
            <DateTime value={snapshot.created_at} />
          </DialogDescription>
        </DialogHeader>
        {target === null ? (
          <>
            <div className="flex items-center gap-2">
              <Button
                variant="ghost"
                size="icon"
                disabled={!path}
                onClick={() => setPath(up)}
                aria-label={t("up")}
              >
                <ArrowUp />
              </Button>
              <code
                className="bg-muted flex-1 truncate rounded-md px-2 py-1 font-mono text-sm"
                data-testid="backup-path"
              >
                ~/{path}
              </code>
              <Button
                variant="outline"
                size="sm"
                disabled={ro}
                onClick={() => pick(path)}
                data-testid="restore-folder"
              >
                {path ? t("restore_folder") : t("restore_all")}
              </Button>
            </div>
            <div
              className="max-h-96 overflow-y-auto rounded-md border"
              role="list"
              aria-label={t("files_label")}
            >
              {files.isPending ? (
                <Skeleton className="m-2 h-24" />
              ) : files.isError ? (
                <p className="text-destructive p-4 text-sm">{errorMessage(files.error)}</p>
              ) : (files.data.entries ?? []).length === 0 ? (
                <p className="text-muted-foreground p-4 text-sm">{t("folder_empty")}</p>
              ) : (
                (files.data.entries ?? []).map((e) => (
                  <div
                    key={e.name}
                    role="listitem"
                    className="flex items-center gap-2 border-b px-3 py-2 last:border-0"
                  >
                    {e.kind === "dir" ? (
                      <button
                        type="button"
                        className="flex flex-1 items-center gap-2 text-left font-medium hover:underline"
                        onClick={() => setPath(join(e.name))}
                      >
                        <Folder className="size-4" /> {e.name}
                      </button>
                    ) : (
                      <span className="flex flex-1 items-center gap-2">
                        <File className="size-4" /> {e.name}
                        <span className="text-muted-foreground text-xs">{formatBytes(e.size, locale)}</span>
                      </span>
                    )}
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={ro}
                      onClick={() => pick(join(e.name))}
                      aria-label={t("restore_item", { name: e.name })}
                    >
                      {t("restore")}
                    </Button>
                  </div>
                ))
              )}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                {t("close")}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <>
            <p className="text-sm">
              {t("restore_what")} <code className="font-mono">~/{target}</code>
            </p>
            <div role="radiogroup" aria-label={t("mode_label")} className="space-y-3">
              <div className="flex items-start gap-2">
                <input
                  type="radio"
                  name="restore-mode"
                  id="restore-copy"
                  className="mt-1"
                  checked={mode === "copy"}
                  onChange={() => setMode("copy")}
                />
                <Label htmlFor="restore-copy" className="block font-normal">
                  <span className="font-medium">{t("mode_copy")}</span>
                  <span className="text-muted-foreground block text-sm">
                    {t("mode_copy_desc", { folder: `restored-${snapshot.snapshot_id.slice(0, 8)}` })}
                  </span>
                </Label>
              </div>
              <div className="flex items-start gap-2">
                <input
                  type="radio"
                  name="restore-mode"
                  id="restore-overwrite"
                  className="mt-1"
                  checked={mode === "overwrite"}
                  onChange={() => setMode("overwrite")}
                />
                <Label htmlFor="restore-overwrite" className="block font-normal">
                  <span className="font-medium">{t("mode_overwrite")}</span>
                  <span className="text-muted-foreground block text-sm">{t("mode_overwrite_desc")}</span>
                </Label>
              </div>
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setTarget(null)}>
                {t("back")}
              </Button>
              <Button
                variant={mode === "overwrite" ? "destructive" : "default"}
                disabled={restore.isPending}
                onClick={() => restore.mutate({ p: target, overwrite: mode === "overwrite" })}
                data-testid="confirm-restore"
              >
                {t("restore")}
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
