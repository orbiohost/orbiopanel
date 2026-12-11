"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@orbiopanel/ui/components/alert-dialog"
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
import { Field, FieldError, FieldLabel } from "@orbiopanel/ui/components/field"
import { Input } from "@orbiopanel/ui/components/input"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowLeft, ExternalLink, Info, KeyRound, Plus, Rocket, Trash2, Undo2 } from "lucide-react"
import Link from "next/link"
import { useTranslations } from "next-intl"
import { useId, useMemo, useState } from "react"
import { Controller, useFieldArray, useForm, type Control } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { CheckboxField, TextField, useValidationMessage } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { PageHeader } from "@/components/page-header"
import { PasswordInput } from "@/components/password-input"
import { AppStatsCard } from "@/components/stats/cards"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call, isApiError } from "@/lib/api/errors"
import { keys, type App, type AppEnvVar, type AppRelease, type Domain } from "@/lib/queries"
import { domainAddSchema, envVarsSchema } from "@/lib/schemas"

import { CertBadge, DnsBadge } from "../../sites/site-ui"
import { AppStatus, runtimeVersion } from "../apps-view"
import { GitAccessCard } from "./app-git"
import { AppLogsCard } from "./app-logs"

type Started = { job: { id: string } }
type EnvForm = z.input<typeof envVarsSchema>

export function AppDetailView({ id, initialJob }: { id: string; initialJob?: string }) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const [job, setJob] = useState<{ id: string; title: string } | null>(
    initialJob ? { id: initialJob, title: t("job_deploy") } : null,
  )
  const [adding, setAdding] = useState(false)
  const [removing, setRemoving] = useState<Domain | null>(null)
  const [editingEnv, setEditingEnv] = useState(false)
  const [rollingBack, setRollingBack] = useState<AppRelease | null>(null)
  // The newest release's job when last looked at (undefined: not loaded yet).
  const [seenJob, setSeenJob] = useState<string | null | undefined>(undefined)

  const app = useQuery({
    queryKey: keys.app(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}", { params: { path: { id } } })),
    retry: (n, e) => !(isApiError(e) && e.status === 404) && n < 2,
    // Pushes deploy through the webhook too: look for those every 15 seconds.
    refetchInterval: (q) => (q.state.data?.status === "deploying" ? 3000 : 15_000),
  })
  const releases = useQuery({
    queryKey: keys.appReleases(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}/releases", { params: { path: { id } } })),
    enabled: app.isSuccess,
    refetchInterval: app.data?.status === "deploying" ? 3000 : 15_000,
  })
  const domains = useQuery({
    queryKey: keys.appDomains(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}/domains", { params: { path: { id } } })),
    enabled: app.isSuccess,
    refetchInterval: (q) =>
      q.state.data?.items?.some((d) => d.certificate?.status === "pending") ? 15_000 : false,
  })

  const env = useQuery({
    queryKey: keys.appEnv(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}/env", { params: { path: { id } } })),
    enabled: app.isSuccess,
  })

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.app(id) })
    if (app.data) void qc.invalidateQueries({ queryKey: keys.apps(app.data.account_id) })
  }
  const started = (title: string) => (res: Started) => {
    setJob({ id: res.job.id, title })
    refresh()
  }
  const onError = (e: unknown) => toast.error(errorMessage(e))

  const deploy = useMutation({
    mutationFn: () => call(api.POST("/api/v1/apps/{id}/deploy", { params: { path: { id } }, body: {} })),
    onSuccess: started(t("job_deploy")),
    onError,
  })

  if (app.isError && isApiError(app.error) && app.error.status === 404) {
    return (
      <Alert>
        <AlertTitle>{t("not_found")}</AlertTitle>
        <AlertDescription>
          <Link href="/apps" className="underline">
            {t("back")}
          </Link>
        </AlertDescription>
      </Alert>
    )
  }
  if (!app.data) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }
  const a = app.data
  const deploying = a.status === "deploying"
  // A deploy that was started elsewhere (or before a reload) shows its log.
  const runningJob = deploying ? releases.data?.items?.[0]?.job_id : undefined
  // A release that appears while the page is open (a push through the
  // webhook) shows its build log, and keeps showing it once it has finished.
  const latestJob = releases.data ? (releases.data.items?.[0]?.job_id ?? null) : undefined
  if (latestJob !== undefined && latestJob !== seenJob) {
    if (latestJob && (seenJob !== undefined || deploying) && job?.id !== latestJob)
      setJob({ id: latestJob, title: t("job_deploy") })
    setSeenJob(latestJob)
  }
  const shownJob = job ?? (runningJob ? { id: runningJob, title: t("job_deploy") } : null)
  const live = releases.data?.items?.find((r) => r.status === "live")

  return (
    <div className="space-y-6">
      <div>
        <Button asChild variant="ghost" size="sm" className="-ml-2">
          <Link href={`/apps?account=${a.account_id}`}>
            <ArrowLeft /> {t("back")}
          </Link>
        </Button>
      </div>
      <PageHeader
        title={a.name}
        description={t("detail_subtitle", {
          url: a.git_url.replace(/^https:\/\//, ""),
          branch: a.git_branch,
        })}
        actions={
          <>
            <Badge variant="outline">{runtimeVersion(t, a.runtime, a.runtime_version)}</Badge>
            <AppStatus status={a.status} />
          </>
        }
      />

      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("deploy_title")}</h2>
          </CardTitle>
          <CardDescription>
            {live
              ? t("live_release", {
                  number: live.number,
                  commit: live.commit_sha.slice(0, 7),
                  message: live.commit_message,
                })
              : t("never_deployed")}
          </CardDescription>
          <CardAction>
            <Button
              onClick={() => deploy.mutate()}
              disabled={deploying || deploy.isPending}
              data-testid="deploy"
            >
              {deploying || deploy.isPending ? <Spinner /> : <Rocket />}{" "}
              {deploying ? t("deploying") : t("deploy_now")}
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent>
          <p className="text-muted-foreground text-sm">{t("deploy_explain")}</p>
        </CardContent>
      </Card>

      {shownJob ? (
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t("last_job")}</h2>
            </CardTitle>
            <CardDescription>{shownJob.title}</CardDescription>
          </CardHeader>
          <CardContent>
            <JobProgress
              key={shownJob.id}
              jobId={shownJob.id}
              onDone={(status) => {
                refresh()
                void qc.invalidateQueries({ queryKey: keys.appReleases(id) })
                void qc.invalidateQueries({ queryKey: keys.appDomains(id) })
                if (status === "succeeded") toast.success(t("job_ok"))
                else toast.error(t("job_failed"))
              }}
            />
          </CardContent>
        </Card>
      ) : null}

      <DomainsCard
        app={a}
        domains={domains.data?.items ?? undefined}
        loading={domains.isPending}
        onAdd={() => setAdding(true)}
        onRemove={setRemoving}
      />
      {/* A new live release means a new container: reconnect to it. */}
      <AppLogsCard key={a.current_release_id ?? "none"} appId={id} />
      <AppStatsCard appId={id} />
      <GitAccessCard appId={id} />
      <EnvCard
        vars={env.data?.items ?? undefined}
        loading={env.isPending}
        onEdit={() => setEditingEnv(true)}
      />
      <ReleasesCard
        releases={releases.data?.items ?? undefined}
        loading={releases.isPending}
        busy={deploying}
        onRollback={setRollingBack}
      />

      {editingEnv ? (
        <EnvSheet
          appId={id}
          saved={env.data?.items ?? []}
          onClose={() => setEditingEnv(false)}
          onSaved={(res) => {
            setEditingEnv(false)
            void qc.invalidateQueries({ queryKey: keys.appEnv(id) })
            if (res.job) {
              toast.success(t("env_saved_restart"))
              started(t("job_restart"))({ job: res.job })
            } else {
              toast.success(t("env_saved_next"))
            }
          }}
        />
      ) : null}
      <RollbackDialog
        appId={id}
        release={rollingBack}
        onClose={() => setRollingBack(null)}
        onStarted={(res) => {
          setRollingBack(null)
          started(t("job_rollback"))(res)
          void qc.invalidateQueries({ queryKey: keys.appReleases(id) })
        }}
      />

      {adding ? (
        <AddDomainSheet
          appId={id}
          onClose={() => setAdding(false)}
          onStarted={(res) => {
            setAdding(false)
            started(t("job_domains"))(res)
          }}
        />
      ) : null}
      <RemoveDomainDialog
        appId={id}
        domain={removing}
        onClose={() => setRemoving(null)}
        onStarted={(res) => {
          setRemoving(null)
          started(t("job_domains"))(res)
        }}
      />
    </div>
  )
}

function DomainsCard({
  app,
  domains,
  loading,
  onAdd,
  onRemove,
}: {
  app: App
  domains?: Domain[]
  loading: boolean
  onAdd: () => void
  onRemove: (d: Domain) => void
}) {
  const t = useTranslations("apps")
  const columns = useMemo(() => {
    const h = columnHelper<Domain>()
    return h.columns([
      h.accessor((r) => `${r.display_name} ${r.name}`, {
        id: "name",
        header: () => t("col_domain"),
        cell: (c) => {
          const d = c.row.original
          const https = d.certificate?.status === "issued" || d.certificate?.status === "expiring"
          return (
            <a
              href={`${https ? "https" : "http"}://${d.name}/`}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex items-center gap-1 font-medium hover:underline"
              aria-label={t("visit", { name: d.display_name })}
            >
              {d.display_name}
              <ExternalLink className="text-muted-foreground size-3" aria-hidden />
            </a>
          )
        },
      }),
      h.display({
        id: "dns",
        header: () => t("col_dns"),
        cell: (c) => <DnsBadge result={c.row.original.dns} />,
      }),
      h.display({
        id: "https",
        header: () => t("col_https"),
        cell: (c) => <CertBadge cert={c.row.original.certificate} />,
      }),
      h.display({
        id: "actions",
        header: () => <span className="sr-only">{t("col_actions")}</span>,
        cell: (c) => (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("remove_domain_for", { name: c.row.original.display_name })}
            onClick={() => onRemove(c.row.original)}
          >
            <Trash2 />
          </Button>
        ),
      }),
    ])
  }, [t, onRemove])
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("domains_title")}</h2>
        </CardTitle>
        <CardDescription>
          {app.current_release_id ? t("domains_desc") : t("domains_desc_new")}
        </CardDescription>
        <CardAction>
          <Button variant="outline" onClick={onAdd} data-testid="add-app-domain">
            <Plus /> {t("add_domain")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        {(domains ?? []).some((d) => d.dns?.status !== "ok") ? (
          <Alert className="mb-4">
            <Info />
            <AlertDescription>{t("dns_hint")}</AlertDescription>
          </Alert>
        ) : null}
        <DataTable
          label={t("domains_title")}
          columns={columns}
          data={domains}
          isLoading={loading}
          getRowId={(r) => r.id}
          empty={{ title: t("no_domains"), description: t("no_domains_hint") }}
        />
      </CardContent>
    </Card>
  )
}

function ReleaseStatus({ status }: { status: AppRelease["status"] }) {
  const t = useTranslations("apps")
  switch (status) {
    case "live":
      return <Badge variant="secondary">{t("release_live")}</Badge>
    case "failed":
      return <Badge variant="destructive">{t("release_failed")}</Badge>
    case "building":
      return <Badge variant="outline">{t("release_building")}</Badge>
    case "ready":
      return <Badge variant="outline">{t("release_ready")}</Badge>
    case "pruned":
      return <Badge variant="outline">{t("release_pruned")}</Badge>
    default:
      return <Badge variant="outline">{t("release_retired")}</Badge>
  }
}

function ReleasesCard({
  releases,
  loading,
  busy,
  onRollback,
}: {
  releases?: AppRelease[]
  loading: boolean
  busy: boolean
  onRollback: (r: AppRelease) => void
}) {
  const t = useTranslations("apps")
  const columns = useMemo(() => {
    const h = columnHelper<AppRelease>()
    return h.columns([
      h.accessor("number", {
        header: () => t("col_release"),
        cell: (c) => <span className="font-medium tabular-nums">#{c.getValue()}</span>,
      }),
      h.accessor((r) => `${r.commit_sha} ${r.commit_message}`, {
        id: "commit",
        header: () => t("col_commit"),
        cell: (c) => {
          const r = c.row.original
          return (
            <div className="flex min-w-0 flex-col gap-0.5">
              {r.commit_sha ? (
                <span className="truncate">
                  <code className="font-mono text-xs">{r.commit_sha.slice(0, 7)}</code> {r.commit_message}
                </span>
              ) : (
                <span className="text-muted-foreground">—</span>
              )}
              {r.error ? <span className="text-destructive text-xs">{r.error}</span> : null}
            </div>
          )
        },
      }),
      h.accessor("status", {
        header: () => t("col_status"),
        cell: (c) => <ReleaseStatus status={c.getValue()} />,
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
          const r = c.row.original
          return r.status === "retired" ? (
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              aria-label={t("rollback_for", { number: r.number })}
              onClick={() => onRollback(r)}
            >
              <Undo2 /> {t("rollback")}
            </Button>
          ) : null
        },
      }),
    ])
  }, [t, busy, onRollback])
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("releases_title")}</h2>
        </CardTitle>
        <CardDescription>{t("releases_desc")}</CardDescription>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("releases_title")}
          columns={columns}
          data={releases}
          isLoading={loading}
          getRowId={(r) => r.id}
          empty={{ title: t("no_releases") }}
        />
      </CardContent>
    </Card>
  )
}

function AddDomainSheet({
  appId,
  onClose,
  onStarted,
}: {
  appId: string
  onClose: () => void
  onStarted: (res: Started) => void
}) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof domainAddSchema>>({
    resolver: zodResolver(domainAddSchema),
    defaultValues: { name: "", add_www: false },
  })
  const add = useMutation({
    mutationFn: (v: z.output<typeof domainAddSchema>) =>
      call(api.POST("/api/v1/apps/{id}/domains", { params: { path: { id: appId } }, body: v })),
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("add_domain")}
      description={t("add_domain_desc")}
      submitLabel={t("add_domain")}
      pending={add.isPending}
      onSubmit={form.handleSubmit((v) => add.mutate(domainAddSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="name"
        label={t("domain_label")}
        placeholder="api.example.com"
        autoComplete="off"
        autoFocus
      />
      <CheckboxField control={form.control} name="add_www" label={t("add_www")} />
    </SideSheetForm>
  )
}

function RemoveDomainDialog({
  appId,
  domain,
  onClose,
  onStarted,
}: {
  appId: string
  domain: Domain | null
  onClose: () => void
  onStarted: (res: Started) => void
}) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const remove = useMutation({
    mutationFn: (d: Domain) =>
      call(
        api.DELETE("/api/v1/apps/{id}/domains/{domain_id}", {
          params: { path: { id: appId, domain_id: d.id } },
        }),
      ),
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <ConfirmDestructive
      open={domain !== null}
      onOpenChange={(o) => !o && onClose()}
      title={t("remove_domain_title", { name: domain?.display_name ?? "" })}
      description={t("remove_domain_desc")}
      actionLabel={t("remove_domain")}
      pending={remove.isPending}
      onConfirm={() => domain && remove.mutate(domain)}
    />
  )
}

function EnvCard({ vars, loading, onEdit }: { vars?: AppEnvVar[]; loading: boolean; onEdit: () => void }) {
  const t = useTranslations("apps")
  const columns = useMemo(() => {
    const h = columnHelper<AppEnvVar>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        cell: (c) => <code className="font-mono text-xs">{c.getValue()}</code>,
      }),
      h.accessor("updated_at", {
        header: () => t("col_updated"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
    ])
  }, [t])
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("env_title")}</h2>
        </CardTitle>
        <CardDescription>{t("env_desc")}</CardDescription>
        <CardAction>
          <Button variant="outline" onClick={onEdit} disabled={loading} data-testid="edit-env">
            <KeyRound /> {t("env_edit")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("env_title")}
          columns={columns}
          data={vars}
          isLoading={loading}
          getRowId={(r) => r.name}
          empty={{ title: t("env_none"), description: t("env_none_hint") }}
        />
      </CardContent>
    </Card>
  )
}

/** One input of the variables sheet, labelled for screen readers only. */
function EnvInput({
  control,
  name,
  label,
  secret = false,
  ...rest
}: {
  control: Control<EnvForm>
  name: `vars.${number}.name` | `vars.${number}.value`
  label: string
  secret?: boolean
  placeholder?: string
  readOnly?: boolean
}) {
  const id = useId()
  const msg = useValidationMessage()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field, fieldState }) => {
        const error = msg(fieldState.error?.message)
        const common = {
          ...rest,
          id,
          name: field.name,
          value: (field.value as string | undefined) ?? "",
          onChange: field.onChange,
          onBlur: field.onBlur,
          ref: field.ref,
          autoComplete: "off",
          spellCheck: false,
          "aria-invalid": fieldState.invalid || undefined,
          "aria-describedby": error ? `${id}-error` : undefined,
        }
        return (
          <Field data-invalid={fieldState.invalid || undefined}>
            <FieldLabel htmlFor={id} className="sr-only">
              {label}
            </FieldLabel>
            {secret ? (
              <PasswordInput {...common} autoComplete="new-password" />
            ) : (
              <Input {...common} className="font-mono" />
            )}
            {error ? <FieldError id={`${id}-error`}>{error}</FieldError> : null}
          </Field>
        )
      }}
    />
  )
}

function EnvSheet({
  appId,
  saved,
  onClose,
  onSaved,
}: {
  appId: string
  saved: AppEnvVar[]
  onClose: () => void
  onSaved: (res: { job?: { id: string } | null }) => void
}) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const form = useForm<EnvForm>({
    resolver: zodResolver(envVarsSchema),
    defaultValues: { vars: saved.map((v) => ({ name: v.name, value: "", saved: true })) },
  })
  const { fields, append, remove } = useFieldArray({ control: form.control, name: "vars" })
  const save = useMutation({
    mutationFn: (v: z.output<typeof envVarsSchema>) =>
      call(
        api.PUT("/api/v1/apps/{id}/env", {
          params: { path: { id: appId } },
          // A saved variable left empty keeps its value.
          body: {
            vars: v.vars.map((x) =>
              x.saved && x.value === "" ? { name: x.name } : { name: x.name, value: x.value },
            ),
          },
        }),
      ),
    onSuccess: onSaved,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("env_title")}
      description={t("env_sheet_desc")}
      submitLabel={t("env_save")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(envVarsSchema.parse(v)))}
    >
      {fields.length === 0 ? (
        <p className="text-muted-foreground text-sm">{t("env_none")}</p>
      ) : (
        <div className="space-y-2">
          <div
            className="text-muted-foreground grid grid-cols-[1fr_1fr_2rem] gap-2 text-xs font-medium"
            aria-hidden
          >
            <span>{t("col_name")}</span>
            <span>{t("col_value")}</span>
          </div>
          {fields.map((f, i) => (
            <div key={f.id} className="grid grid-cols-[1fr_1fr_2rem] items-start gap-2">
              <EnvInput
                control={form.control}
                name={`vars.${i}.name`}
                label={t("env_name_label", { n: i + 1 })}
                placeholder="DATABASE_URL"
                readOnly={f.saved}
              />
              <EnvInput
                control={form.control}
                name={`vars.${i}.value`}
                label={t("env_value_label", { n: i + 1 })}
                placeholder={f.saved ? t("env_saved_placeholder") : undefined}
                secret
              />
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                className="mt-1"
                aria-label={t("env_remove", { n: i + 1 })}
                onClick={() => remove(i)}
              >
                <Trash2 />
              </Button>
            </div>
          ))}
        </div>
      )}
      <Button
        type="button"
        variant="outline"
        onClick={() => append({ name: "", value: "", saved: false })}
        disabled={fields.length >= 100}
        data-testid="add-env"
      >
        <Plus /> {t("env_add")}
      </Button>
    </SideSheetForm>
  )
}

function RollbackDialog({
  appId,
  release,
  onClose,
  onStarted,
}: {
  appId: string
  release: AppRelease | null
  onClose: () => void
  onStarted: (res: Started) => void
}) {
  const t = useTranslations("apps")
  const tc = useTranslations("confirm")
  const errorMessage = useErrorMessage()
  const rollback = useMutation({
    mutationFn: (r: AppRelease) =>
      call(
        api.POST("/api/v1/apps/{id}/releases/{release_id}/rollback", {
          params: { path: { id: appId, release_id: r.id } },
        }),
      ),
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <AlertDialog open={release !== null} onOpenChange={(o) => !o && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("rollback_title", { number: release?.number ?? 0 })}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("rollback_desc", {
              number: release?.number ?? 0,
              commit: release?.commit_sha.slice(0, 7) ?? "",
            })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={rollback.isPending}>{tc("cancel")}</AlertDialogCancel>
          <Button onClick={() => release && rollback.mutate(release)} disabled={rollback.isPending}>
            {rollback.isPending ? <Spinner /> : <Undo2 />} {t("rollback")}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
