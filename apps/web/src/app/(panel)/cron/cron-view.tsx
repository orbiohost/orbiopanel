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
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Field, FieldLabel } from "@orbiopanel/ui/components/field"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { Switch } from "@orbiopanel/ui/components/switch"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Clock, MoreHorizontal, Plus, RefreshCw } from "lucide-react"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useEffect, useId, useMemo, useState } from "react"
import { useForm, useWatch } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { CheckboxField, TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { CRON_PRESETS, describeSchedule, presetFor } from "@/lib/cron"
import { keys, type CronJob, type CronRun, type HostingAccount } from "@/lib/queries"
import { cronJobSchema } from "@/lib/schemas"

const CUSTOM = "custom"

function readOnly(a: HostingAccount): boolean {
  return a.status === "suspended" || a.desired_status === "suspended"
}

export function CronView() {
  const t = useTranslations("cron")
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
      <PageHeader title={tn("cron")} description={td("cron")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Clock />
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
          <AccountCron key={account.id} account={account} initialJob={params.get("job")} />
        </>
      ) : null}
    </>
  )
}

type Dialog = { kind: "new" } | { kind: "edit" | "delete" | "runs"; job: CronJob }

function AccountCron({ account, initialJob }: { account: HostingAccount; initialJob: string | null }) {
  const t = useTranslations("cron")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const close = () => {
    setLinkedDone(true)
    setDialog(null)
  }
  const refresh = () => qc.invalidateQueries({ queryKey: keys.cron(account.id) })

  const jobs = useQuery({
    queryKey: keys.cron(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/cron", { params: { path: { id: account.id } } })),
    refetchInterval: 60_000,
  })
  const items = jobs.data?.items ?? []
  const atLimit = jobs.isSuccess && items.length >= jobs.data.limit

  // A notification links to /cron?account=…&job=…: show that job's runs
  // until the dialog is closed.
  const [linkedDone, setLinkedDone] = useState(false)
  const linkedJob = !linkedDone && initialJob ? items.find((j) => j.id === initialJob) : undefined
  const shown: Dialog | null = dialog ?? (linkedJob ? { kind: "runs", job: linkedJob } : null)

  const toggle = useMutation({
    mutationFn: (v: { job: CronJob; enabled: boolean }) =>
      call(
        api.PATCH("/api/v1/cron/{id}", {
          params: { path: { id: v.job.id } },
          body: { enabled: v.enabled },
        }),
      ),
    onSuccess: (job) => {
      toast.success(job.enabled ? t("turned_on") : t("turned_off"))
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const setEnabled = toggle.mutate
  const remove = useMutation({
    mutationFn: (job: CronJob) => call(api.DELETE("/api/v1/cron/{id}", { params: { path: { id: job.id } } })),
    onSuccess: () => {
      toast.success(t("deleted"))
      close()
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const columns = useMemo(() => {
    const h = columnHelper<CronJob>()
    return h.columns([
      h.accessor("schedule", {
        header: () => t("col_schedule"),
        cell: (c) => <ScheduleCell schedule={c.getValue()} />,
      }),
      h.accessor("command", {
        header: () => t("col_command"),
        cell: (c) => (
          <code className="line-clamp-2 max-w-md font-mono text-sm break-all" title={c.getValue()}>
            {c.getValue()}
          </code>
        ),
      }),
      h.accessor((r) => r.last_run?.started_at ?? "", {
        id: "last_run",
        header: () => t("col_last_run"),
        sortFn: "datetime",
        cell: (c) => {
          const job = c.row.original
          return job.last_run ? (
            <button
              type="button"
              className="flex flex-col items-start gap-1 text-left"
              onClick={() => setDialog({ kind: "runs", job })}
            >
              <span className="sr-only">{t("history_for", { command: job.command })}: </span>
              <RunStatus run={job.last_run} />
              <span className="text-muted-foreground text-xs">
                <DateTime value={job.last_run.started_at} relative />
              </span>
            </button>
          ) : (
            <span className="text-muted-foreground text-sm">{t("never_run")}</span>
          )
        },
      }),
      h.accessor((r) => r.next_runs?.[0] ?? "", {
        id: "next_run",
        header: () => t("col_next_run"),
        sortFn: "datetime",
        cell: (c) => {
          const next = c.row.original.next_runs?.[0]
          return next ? (
            <DateTime value={next} />
          ) : (
            <span className="text-muted-foreground text-sm">{t("off")}</span>
          )
        },
      }),
      h.accessor("enabled", {
        header: () => t("col_enabled"),
        enableSorting: false,
        cell: (c) => {
          const job = c.row.original
          return (
            <Switch
              checked={job.enabled}
              disabled={ro}
              aria-label={t("enabled_for", { command: job.command })}
              onCheckedChange={(v) => setEnabled({ job, enabled: v })}
            />
          )
        },
      }),
      h.display({
        id: "actions",
        header: () => <span className="sr-only">{t("col_actions")}</span>,
        cell: (c) => {
          const job = c.row.original
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label={t("actions_for", { command: job.command })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setDialog({ kind: "runs", job })}>
                  {t("history")}
                </DropdownMenuItem>
                {ro ? null : (
                  <>
                    <DropdownMenuItem onSelect={() => setDialog({ kind: "edit", job })}>
                      {t("edit")}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      onSelect={() => setDialog({ kind: "delete", job })}
                    >
                      {t("delete")}
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, ro, setEnabled])

  return (
    <div className="flex flex-col gap-6">
      {ro ? (
        <p className="text-muted-foreground text-sm" role="status">
          {t("suspended_read_only")}
        </p>
      ) : null}
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("title")}</h2>
          </CardTitle>
          <CardDescription>
            {jobs.isSuccess ? t("count", { count: items.length, limit: jobs.data.limit }) : t("desc")}
          </CardDescription>
          {!ro ? (
            <CardAction>
              <Button
                onClick={() => setDialog({ kind: "new" })}
                disabled={!jobs.isSuccess || atLimit}
                data-testid="new-cron-job"
              >
                <Plus /> {t("new_job")}
              </Button>
            </CardAction>
          ) : null}
        </CardHeader>
        <CardContent>
          {jobs.isError ? (
            <Alert variant="destructive" className="mb-4">
              <AlertDescription>{errorMessage(jobs.error)}</AlertDescription>
            </Alert>
          ) : null}
          <DataTable
            label={t("title")}
            columns={columns}
            data={jobs.isError ? [] : (jobs.data?.items ?? undefined)}
            isLoading={jobs.isPending}
            getRowId={(r) => r.id}
            empty={{ title: t("empty"), description: t("empty_hint") }}
          />
          <p className="text-muted-foreground mt-3 text-xs">{t("utc_note")}</p>
        </CardContent>
      </Card>

      {shown?.kind === "new" || shown?.kind === "edit" ? (
        <JobSheet
          account={account}
          job={shown.kind === "edit" ? shown.job : undefined}
          onClose={close}
          onSaved={() => void refresh()}
        />
      ) : null}
      {shown?.kind === "runs" ? (
        <RunsDialog
          job={shown.job}
          onClose={() => {
            // Reading the history may have found new runs: show them in the list.
            close()
            void refresh()
          }}
        />
      ) : null}
      <ConfirmDestructive
        open={shown?.kind === "delete"}
        onOpenChange={(o) => !o && close()}
        title={t("delete_title")}
        description={t("delete_desc", { command: shown?.kind === "delete" ? shown.job.command : "" })}
        actionLabel={t("delete")}
        pending={remove.isPending}
        onConfirm={() => shown?.kind === "delete" && remove.mutate(shown.job)}
      />
    </div>
  )
}

function ScheduleCell({ schedule }: { schedule: string }) {
  const t = useTranslations("cron")
  const label = describeSchedule(schedule)
  return (
    <div className="flex flex-col gap-0.5">
      <code className="font-mono text-sm whitespace-nowrap">{schedule}</code>
      {label ? (
        <span className="text-muted-foreground text-xs">{t(label as Parameters<typeof t>[0])}</span>
      ) : null}
    </div>
  )
}

function RunStatus({ run }: { run: CronRun }) {
  const t = useTranslations("cron")
  switch (run.status) {
    case "succeeded":
      return <Badge variant="secondary">{t("status_succeeded")}</Badge>
    case "failed":
      return <Badge variant="destructive">{t("status_failed", { code: run.exit_code ?? 0 })}</Badge>
    case "interrupted":
      return <Badge variant="outline">{t("status_interrupted")}</Badge>
    default:
      return <Badge variant="outline">{t("status_running")}</Badge>
  }
}

/** Waits until value has not changed for ms. */
function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms)
    return () => clearTimeout(id)
  }, [value, ms])
  return v
}

function JobSheet({
  account,
  job,
  onClose,
  onSaved,
}: {
  account: HostingAccount
  job?: CronJob
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("cron")
  const errorMessage = useErrorMessage()
  const presetId = useId()
  const form = useForm<z.input<typeof cronJobSchema>>({
    resolver: zodResolver(cronJobSchema),
    defaultValues: {
      schedule: job?.schedule ?? "*/15 * * * *",
      command: job?.command ?? "",
      enabled: job?.enabled ?? true,
      notify_on_failure: job?.notify_on_failure ?? false,
    },
  })
  const schedule = useWatch({ control: form.control, name: "schedule" })
  const preset = presetFor(schedule) ?? CUSTOM
  const checked = useDebounced(schedule.trim(), 400)
  const preview = useQuery({
    queryKey: keys.cronPreview(checked),
    queryFn: () => call(api.POST("/api/v1/cron/preview", { body: { schedule: checked } })),
    enabled: checked !== "" && checked.length <= 128,
    retry: false,
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof cronJobSchema>) =>
      job
        ? call(api.PATCH("/api/v1/cron/{id}", { params: { path: { id: job.id } }, body: v }))
        : call(api.POST("/api/v1/accounts/{id}/cron", { params: { path: { id: account.id } }, body: v })),
    onSuccess: () => {
      toast.success(job ? t("saved") : t("created"))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={job ? t("sheet_edit_title") : t("sheet_new_title")}
      description={t("sheet_desc")}
      submitLabel={job ? t("save") : t("create")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(cronJobSchema.parse(v)))}
    >
      <Field>
        <FieldLabel htmlFor={presetId}>{t("preset_label")}</FieldLabel>
        <Select
          value={preset}
          onValueChange={(v) => {
            const p = CRON_PRESETS.find((x) => x.key === v)
            if (p) form.setValue("schedule", p.schedule, { shouldValidate: true })
          }}
        >
          <SelectTrigger id={presetId} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {CRON_PRESETS.map((p) => (
              <SelectItem key={p.key} value={p.key}>
                {t(`preset_${p.key}`)}
              </SelectItem>
            ))}
            <SelectItem value={CUSTOM}>{t("preset_custom")}</SelectItem>
          </SelectContent>
        </Select>
      </Field>
      <TextField
        control={form.control}
        name="schedule"
        label={t("schedule_label")}
        description={t("schedule_help")}
        placeholder="*/15 * * * *"
        autoComplete="off"
      />
      <div className="-mt-3 text-sm" aria-live="polite" data-testid="cron-preview">
        {checked === "" ? null : preview.isError ? (
          <p className="text-destructive">{errorMessage(preview.error)}</p>
        ) : preview.isSuccess ? (
          <div className="text-muted-foreground">
            <span>{t("preview_label")}: </span>
            {(preview.data.next_runs ?? []).map((r, i) => (
              <span key={r}>
                {i > 0 ? ", " : null}
                <DateTime value={r} />
              </span>
            ))}
          </div>
        ) : (
          <p className="text-muted-foreground">{t("preview_checking")}</p>
        )}
      </div>
      <TextField
        control={form.control}
        name="command"
        label={t("command_label")}
        description={t("command_help")}
        placeholder="wp cron event run --due-now"
        autoComplete="off"
        autoFocus={!job}
      />
      <CheckboxField control={form.control} name="enabled" label={t("enabled_label")} />
      <CheckboxField
        control={form.control}
        name="notify_on_failure"
        label={t("notify_label")}
        description={t("notify_help")}
      />
    </SideSheetForm>
  )
}

function durationSeconds(run: CronRun): number | undefined {
  if (!run.finished_at) return undefined
  return Math.max(0, Math.round((Date.parse(run.finished_at) - Date.parse(run.started_at)) / 1000))
}

function RunsDialog({ job, onClose }: { job: CronJob; onClose: () => void }) {
  const t = useTranslations("cron")
  const errorMessage = useErrorMessage()
  const runs = useQuery({
    queryKey: keys.cronRuns(job.id),
    queryFn: () => call(api.GET("/api/v1/cron/{id}/runs", { params: { path: { id: job.id } } })),
  })
  const items = runs.data?.items ?? []
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{t("history_title")}</DialogTitle>
          <DialogDescription className="font-mono break-all">{job.command}</DialogDescription>
        </DialogHeader>
        <div className="max-h-[60vh] overflow-y-auto" data-testid="cron-runs">
          {runs.isPending ? (
            <div className="flex justify-center py-8">
              <Spinner />
            </div>
          ) : runs.isError ? (
            <Alert variant="destructive">
              <AlertDescription>{errorMessage(runs.error)}</AlertDescription>
            </Alert>
          ) : items.length === 0 ? (
            <p className="text-muted-foreground py-6 text-center text-sm">{t("history_empty")}</p>
          ) : (
            <ol className="flex flex-col gap-3">
              {items.map((r, i) => {
                const secs = durationSeconds(r)
                return (
                  <li key={r.id} className="rounded-lg border p-3">
                    <details open={i === 0}>
                      <summary className="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 text-sm">
                        <RunStatus run={r} />
                        <DateTime value={r.started_at} />
                        {secs !== undefined ? (
                          <span className="text-muted-foreground">{t("duration", { seconds: secs })}</span>
                        ) : null}
                      </summary>
                      {r.output ? (
                        <pre className="bg-muted mt-3 max-h-80 overflow-auto rounded-md p-3 font-mono text-xs break-all whitespace-pre-wrap">
                          {r.output}
                        </pre>
                      ) : (
                        <p className="text-muted-foreground mt-3 text-sm">{t("output_empty")}</p>
                      )}
                      {r.output_truncated ? (
                        <p className="text-muted-foreground mt-2 text-xs">{t("output_truncated")}</p>
                      ) : null}
                    </details>
                  </li>
                )
              })}
            </ol>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => void runs.refetch()} disabled={runs.isFetching}>
            {runs.isFetching ? <Spinner /> : <RefreshCw />} {t("refresh")}
          </Button>
          <Button onClick={onClose}>{t("close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
