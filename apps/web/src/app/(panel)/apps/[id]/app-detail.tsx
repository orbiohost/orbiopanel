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
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowLeft, ExternalLink, Info, Plus, Rocket, Trash2 } from "lucide-react"
import Link from "next/link"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { CheckboxField, TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call, isApiError } from "@/lib/api/errors"
import { keys, type App, type AppRelease, type Domain } from "@/lib/queries"
import { domainAddSchema } from "@/lib/schemas"

import { CertBadge, DnsBadge } from "../../sites/site-ui"
import { AppStatus } from "../apps-view"

type Started = { job: { id: string } }

export function AppDetailView({ id, initialJob }: { id: string; initialJob?: string }) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const [job, setJob] = useState<{ id: string; title: string } | null>(
    initialJob ? { id: initialJob, title: t("job_deploy") } : null,
  )
  const [adding, setAdding] = useState(false)
  const [removing, setRemoving] = useState<Domain | null>(null)

  const app = useQuery({
    queryKey: keys.app(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}", { params: { path: { id } } })),
    retry: (n, e) => !(isApiError(e) && e.status === 404) && n < 2,
    refetchInterval: (q) => (q.state.data?.status === "deploying" ? 3000 : false),
  })
  const releases = useQuery({
    queryKey: keys.appReleases(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}/releases", { params: { path: { id } } })),
    enabled: app.isSuccess,
    refetchInterval: app.data?.status === "deploying" ? 3000 : false,
  })
  const domains = useQuery({
    queryKey: keys.appDomains(id),
    queryFn: () => call(api.GET("/api/v1/apps/{id}/domains", { params: { path: { id } } })),
    enabled: app.isSuccess,
    refetchInterval: (q) =>
      q.state.data?.items?.some((d) => d.certificate?.status === "pending") ? 15_000 : false,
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
            <Badge variant="outline">{t("node_version", { version: a.runtime_version })}</Badge>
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
      <ReleasesCard releases={releases.data?.items ?? undefined} loading={releases.isPending} />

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
    default:
      return <Badge variant="outline">{t("release_retired")}</Badge>
  }
}

function ReleasesCard({ releases, loading }: { releases?: AppRelease[]; loading: boolean }) {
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
    ])
  }, [t])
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
