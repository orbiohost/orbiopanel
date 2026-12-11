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
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { Switch } from "@orbiopanel/ui/components/switch"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Copy, ExternalLink, Globe, RefreshCw, Trash2 } from "lucide-react"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useId, useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { SelectField, TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData, type Site, type WordPress, type WpComponent } from "@/lib/queries"
import { wpInstallSchema } from "@/lib/schemas"

export function WordPressView() {
  const t = useTranslations("wordpress")
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const params = useSearchParams()
  const router = useRouter()
  const pathname = usePathname()
  const sites = useQuery({ queryKey: keys.sites, queryFn: () => call(api.GET("/api/v1/sites")) })
  const usable = useMemo(() => (sites.data?.items ?? []).filter((s) => s.status !== "deleting"), [sites.data])
  const site = usable.find((s) => s.id === params.get("site")) ?? usable[0]

  return (
    <>
      <PageHeader title={tn("wordpress")} description={td("wordpress")} />
      {sites.isSuccess && !site ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Globe />
              </EmptyMedia>
              <EmptyTitle>{t("no_sites_title")}</EmptyTitle>
              <EmptyDescription>{t("no_sites_desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : site ? (
        <>
          <div className="mb-4 flex justify-end">
            <Select value={site.id} onValueChange={(id) => router.push(`${pathname}?site=${id}`)}>
              <SelectTrigger className="w-72" aria-label={t("site_label")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {usable.map((s) => (
                  <SelectItem key={s.id} value={s.id}>
                    {s.primary_domain_display || s.doc_root}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <SiteWordPress key={site.id} site={site} />
        </>
      ) : null}
    </>
  )
}

/** A WordPress job being followed; an install also shows its password once. */
type Run = { jobId: string; title: string; secret?: { user: string; password: string } }

function useWpError() {
  const te = useTranslations("errors")
  return (code: string) =>
    te.has(code as Parameters<typeof te>[0]) ? te(code as Parameters<typeof te>[0]) : code
}

function SiteWordPress({ site }: { site: Site }) {
  const t = useTranslations("wordpress")
  const errorMessage = useErrorMessage()
  const wpError = useWpError()
  const qc = useQueryClient()
  const [installing, setInstalling] = useState(false)
  const [run, setRun] = useState<Run | null>(null)
  const refresh = () => qc.invalidateQueries({ queryKey: keys.wordpress(site.id) })
  const wp = useQuery({
    queryKey: keys.wordpress(site.id),
    queryFn: () => call(api.GET("/api/v1/sites/{id}/wordpress", { params: { path: { id: site.id } } })),
    refetchInterval: (q) => (q.state.data?.install?.status === "installing" ? 5000 : false),
  })
  const inst = wp.data?.install ?? null

  const start = (title: string) => ({
    onSuccess: (res: { job: { id: string } }) => setRun({ jobId: res.job.id, title }),
    onError: (e: unknown) => toast.error(errorMessage(e)),
  })
  const path = { params: { path: { id: site.id } } }
  const scan = useMutation({
    mutationFn: () => call(api.POST("/api/v1/sites/{id}/wordpress/scan", path)),
    ...start(t("scan_title")),
  })
  const purge = useMutation({
    mutationFn: () => call(api.POST("/api/v1/sites/{id}/wordpress/purge", path)),
    ...start(t("purge_title")),
  })
  const cache = useMutation({
    mutationFn: (enabled: boolean) =>
      call(api.POST("/api/v1/sites/{id}/wordpress/lscache", { ...path, body: { enabled } })),
    onSuccess: (res, enabled) =>
      setRun({ jobId: res.job.id, title: enabled ? t("cache_on_title") : t("cache_off_title") }),
    onError: (e: unknown) => toast.error(errorMessage(e)),
  })
  const update = useMutation({
    mutationFn: (body: { core?: boolean; plugins?: string[]; themes?: string[] }) =>
      call(api.POST("/api/v1/sites/{id}/wordpress/update", { ...path, body })),
    ...start(t("update_title")),
  })
  const busy = scan.isPending || purge.isPending || cache.isPending || update.isPending

  if (wp.isPending) {
    return (
      <div className="flex justify-center py-16">
        <Spinner />
      </div>
    )
  }
  if (wp.isError) {
    return (
      <Alert variant="destructive">
        <AlertDescription>{errorMessage(wp.error)}</AlertDescription>
      </Alert>
    )
  }

  // The edge serves every site's domains over HTTPS.
  const siteUrl = site.primary_domain ? `https://${site.primary_domain}` : ""

  return (
    <div className="flex flex-col gap-6">
      {!inst || inst.status === "failed" ? (
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t("install_title")}</h2>
            </CardTitle>
            <CardDescription>{t("install_desc")}</CardDescription>
            <CardAction>
              <Button
                onClick={() => setInstalling(true)}
                disabled={!wp.data.can_install}
                data-testid="wp-install"
              >
                {inst ? t("install_again") : t("install")}
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            {inst?.status === "failed" ? (
              <Alert variant="destructive">
                <AlertTitle>{t("install_failed")}</AlertTitle>
                <AlertDescription data-testid="wp-last-error">
                  {wpError(inst.last_error ?? "")}
                </AlertDescription>
              </Alert>
            ) : null}
            {wp.data.blocker ? (
              <Alert>
                <AlertDescription>{wpError(wp.data.blocker)}</AlertDescription>
              </Alert>
            ) : null}
            <ul className="text-muted-foreground list-disc space-y-1 ps-5 text-sm">
              <li>{t("install_point_checksums")}</li>
              <li>{t("install_point_db")}</li>
              <li>{t("install_point_cache")}</li>
              <li>{t("install_point_password")}</li>
            </ul>
          </CardContent>
        </Card>
      ) : inst.status === "installing" ? (
        <Card>
          <CardHeader>
            <CardTitle>
              <h2>{t("installing_title")}</h2>
            </CardTitle>
            <CardDescription>{t("installing_desc")}</CardDescription>
          </CardHeader>
          <CardContent>
            <div className="flex items-center gap-2 text-sm" role="status">
              <Spinner /> {t("installing_status")}
            </div>
          </CardContent>
        </Card>
      ) : (
        <ActiveWordPress
          inst={inst}
          siteUrl={siteUrl}
          busy={busy}
          onScan={() => scan.mutate()}
          onPurge={() => purge.mutate()}
          onCache={(on) => cache.mutate(on)}
          onUpdate={(body) => update.mutate(body)}
        />
      )}

      {installing ? (
        <InstallSheet
          site={site}
          onClose={() => setInstalling(false)}
          onStarted={(r) => {
            setRun(r)
            void refresh()
          }}
        />
      ) : null}
      {run ? <WpJobDialog run={run} onFinished={() => void refresh()} onClose={() => setRun(null)} /> : null}
    </div>
  )
}

function ActiveWordPress({
  inst,
  siteUrl,
  busy,
  onScan,
  onPurge,
  onCache,
  onUpdate,
}: {
  inst: WordPress
  siteUrl: string
  busy: boolean
  onScan: () => void
  onPurge: () => void
  onCache: (on: boolean) => void
  onUpdate: (body: { core?: boolean; plugins?: string[]; themes?: string[] }) => void
}) {
  const t = useTranslations("wordpress")
  const cacheId = useId()
  const plugins = inst.plugins ?? []
  const themes = inst.themes ?? []
  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("overview_title")}</h2>
          </CardTitle>
          <CardDescription>
            {inst.scanned_at ? (
              <>
                {t("checked")} <DateTime value={inst.scanned_at} relative />
              </>
            ) : null}
          </CardDescription>
          <CardAction className="flex flex-wrap gap-2">
            <Button variant="outline" onClick={onScan} disabled={busy} data-testid="wp-scan">
              <RefreshCw /> {t("scan")}
            </Button>
            {siteUrl ? (
              <Button variant="outline" asChild>
                <a href={`${siteUrl}/wp-admin/`} target="_blank" rel="noopener noreferrer">
                  <ExternalLink /> {t("open_admin")}
                </a>
              </Button>
            ) : null}
          </CardAction>
        </CardHeader>
        <CardContent>
          <dl className="grid gap-4 text-sm sm:grid-cols-[auto_1fr] sm:gap-x-8">
            <dt className="text-muted-foreground">{t("version")}</dt>
            <dd className="flex flex-wrap items-center gap-2">
              <span className="font-mono" data-testid="wp-version">
                {inst.version}
              </span>
              {inst.update_version ? (
                <>
                  <Badge variant="secondary">{t("update_available", { version: inst.update_version })}</Badge>
                  <Button size="sm" onClick={() => onUpdate({ core: true })} disabled={busy}>
                    {t("update_core")}
                  </Button>
                </>
              ) : (
                <Badge variant="outline">{t("up_to_date")}</Badge>
              )}
            </dd>
            <dt className="text-muted-foreground">{t("admin_user")}</dt>
            <dd className="font-mono">{inst.admin_user}</dd>
            <dt className="text-muted-foreground">{t("path")}</dt>
            <dd className="font-mono break-all">{inst.path}</dd>
            <dt className="text-muted-foreground">
              <Label htmlFor={cacheId}>{t("lscache")}</Label>
            </dt>
            <dd className="flex flex-wrap items-center gap-3">
              <Switch
                id={cacheId}
                checked={inst.lscache_enabled}
                onCheckedChange={onCache}
                disabled={busy}
                data-testid="wp-lscache"
              />
              <span className="text-muted-foreground">
                {inst.lscache_enabled ? t("lscache_on") : t("lscache_off")}
              </span>
              <Button
                size="sm"
                variant="outline"
                onClick={onPurge}
                disabled={busy || !inst.lscache_enabled}
                data-testid="wp-purge"
              >
                <Trash2 /> {t("purge")}
              </Button>
            </dd>
          </dl>
          {inst.last_error ? (
            <Alert variant="destructive" className="mt-4">
              <AlertDescription>{inst.last_error}</AlertDescription>
            </Alert>
          ) : null}
        </CardContent>
      </Card>
      <ComponentCard
        kind="plugins"
        items={plugins}
        busy={busy}
        onUpdate={(names) => onUpdate({ plugins: names })}
      />
      <ComponentCard
        kind="themes"
        items={themes}
        busy={busy}
        onUpdate={(names) => onUpdate({ themes: names })}
      />
    </>
  )
}

function ComponentCard({
  kind,
  items,
  busy,
  onUpdate,
}: {
  kind: "plugins" | "themes"
  items: WpComponent[]
  busy: boolean
  onUpdate: (names: string[]) => void
}) {
  const t = useTranslations("wordpress")
  const outdated = items.filter((i) => i.update_version)
  const columns = useMemo(() => {
    const h = columnHelper<WpComponent>()
    return h.columns([
      h.accessor("title", {
        header: () => t("col_name"),
        cell: (c) => (
          <div className="flex flex-col">
            <span>{c.getValue() || c.row.original.name}</span>
            <span className="text-muted-foreground font-mono text-xs">{c.row.original.name}</span>
          </div>
        ),
      }),
      h.accessor("version", {
        header: () => t("col_version"),
        cell: (c) => <span className="font-mono text-sm">{c.getValue()}</span>,
      }),
      h.accessor("status", {
        header: () => t("col_status"),
        cell: (c) => (
          <Badge variant={c.getValue() === "active" ? "secondary" : "outline"}>
            {t.has(`status_${c.getValue()}` as Parameters<typeof t>[0])
              ? t(`status_${c.getValue()}` as Parameters<typeof t>[0])
              : c.getValue()}
          </Badge>
        ),
      }),
      h.accessor((r) => r.update_version ?? "", {
        id: "update",
        header: () => t("col_update"),
        cell: (c) =>
          c.getValue() ? (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => onUpdate([c.row.original.name])}
              aria-label={t("update_one", {
                name: c.row.original.title || c.row.original.name,
                version: c.getValue(),
              })}
            >
              {t("update_to", { version: c.getValue() })}
            </Button>
          ) : (
            <span className="text-muted-foreground text-sm">{t("up_to_date")}</span>
          ),
      }),
    ])
  }, [t, busy, onUpdate])
  const title = kind === "plugins" ? t("plugins_title") : t("themes_title")
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{title}</h2>
        </CardTitle>
        <CardDescription>{t("updates_count", { count: outdated.length })}</CardDescription>
        {outdated.length > 0 ? (
          <CardAction>
            <Button onClick={() => onUpdate(outdated.map((i) => i.name))} disabled={busy}>
              {t("update_all")}
            </Button>
          </CardAction>
        ) : null}
      </CardHeader>
      <CardContent>
        <DataTable
          label={title}
          columns={columns}
          data={items}
          getRowId={(r) => r.name}
          empty={{ title: kind === "plugins" ? t("plugins_empty") : t("themes_empty") }}
        />
      </CardContent>
    </Card>
  )
}

function InstallSheet({
  site,
  onClose,
  onStarted,
}: {
  site: Site
  onClose: () => void
  onStarted: (run: Run) => void
}) {
  const t = useTranslations("wordpress")
  const me = useMeData()
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof wpInstallSchema>>({
    resolver: zodResolver(wpInstallSchema),
    defaultValues: {
      title: site.primary_domain_display || "",
      admin_user: "",
      admin_email: me.email,
      locale: "en_US",
    },
  })
  const install = useMutation({
    mutationFn: (v: z.output<typeof wpInstallSchema>) =>
      call(api.POST("/api/v1/sites/{id}/wordpress", { params: { path: { id: site.id } }, body: v })),
    onSuccess: (res) => {
      onClose()
      onStarted({
        jobId: res.job.id,
        title: t("installing_title"),
        secret: { user: res.admin_user, password: res.admin_password },
      })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("install_sheet_title")}
      description={t("install_sheet_desc", { domain: site.primary_domain_display })}
      submitLabel={t("install")}
      pending={install.isPending}
      onSubmit={form.handleSubmit((v) => install.mutate(wpInstallSchema.parse(v)))}
    >
      <TextField control={form.control} name="title" label={t("site_title")} autoFocus />
      <TextField
        control={form.control}
        name="admin_user"
        label={t("admin_user")}
        description={t("admin_user_help")}
        autoComplete="off"
      />
      <TextField control={form.control} name="admin_email" label={t("admin_email")} type="email" />
      <SelectField
        control={form.control}
        name="locale"
        label={t("language")}
        options={[
          { value: "en_US", label: "English (United States)" },
          { value: "hi_IN", label: "हिन्दी" },
        ]}
      />
    </SideSheetForm>
  )
}

/** Follows a WordPress job. After an install starts, shows the admin password once. */
function WpJobDialog({
  run,
  onFinished,
  onClose,
}: {
  run: Run
  onFinished: () => void
  onClose: () => void
}) {
  const t = useTranslations("wordpress")
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{run.title}</DialogTitle>
          <DialogDescription>{run.secret ? t("password_desc") : t("job_desc")}</DialogDescription>
        </DialogHeader>
        {run.secret ? (
          <div className="flex flex-col gap-2">
            <dl className="bg-muted/60 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 rounded-lg border p-4 text-sm">
              <dt className="text-muted-foreground">{t("admin_user")}</dt>
              <dd className="font-mono break-all">{run.secret.user}</dd>
              <dt className="text-muted-foreground">{t("password")}</dt>
              <dd className="font-mono break-all" data-testid="wp-password">
                {run.secret.password}
              </dd>
            </dl>
            <div>
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  const pw = run.secret?.password
                  if (pw) void navigator.clipboard.writeText(pw).then(() => toast.success(t("copied")))
                }}
              >
                <Copy /> {t("copy")}
              </Button>
            </div>
          </div>
        ) : null}
        <JobProgress jobId={run.jobId} onDone={() => onFinished()} />
        <DialogFooter>
          <Button onClick={onClose}>{t("close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
