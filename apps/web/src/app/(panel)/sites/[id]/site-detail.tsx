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
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { FieldGroup } from "@orbiopanel/ui/components/field"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  ArrowLeft,
  CornerUpRight,
  ExternalLink,
  FileKey,
  Info,
  LockKeyhole,
  MoreHorizontal,
  Plus,
  RadioTower,
  RotateCcw,
  Settings2,
  ShieldCheck,
  Star,
  Trash2,
  Undo2,
} from "lucide-react"
import Link from "next/link"
import { useRouter } from "next/navigation"
import { useFormatter, useTranslations } from "next-intl"
import { useEffect, useMemo, useRef, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { CheckboxField, SelectField, TextareaField, TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { PageHeader } from "@/components/page-header"
import { SiteTrafficCard } from "@/components/stats/cards"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call, isApiError } from "@/lib/api/errors"
import { keys, type Domain, type SiteDetail } from "@/lib/queries"
import { certUploadSchema, domainAddSchema, siteSettingsSchema, STATIC_PHP } from "@/lib/schemas"

import { CertBadge, DnsBadge, PhpBadge, SITE_BUSY, SiteStatusBadge } from "../site-ui"

type RunningJob = { id: string; title: string } | null
type Change = { site: { primary_domain_display: string }; job: { id: string } }

export function SiteDetailView({ id, initialJob }: { id: string; initialJob?: string }) {
  const t = useTranslations("sites")
  const te = useTranslations("errors")
  const errorMessage = useErrorMessage()
  const router = useRouter()
  const qc = useQueryClient()
  const [job, setJob] = useState<RunningJob>(initialJob ? { id: initialJob, title: t("job_create") } : null)
  const [addingDomain, setAddingDomain] = useState(false)
  const [removing, setRemoving] = useState<Domain | null>(null)
  const [uploading, setUploading] = useState<Domain | null>(null)
  const [deleting, setDeleting] = useState(false)
  const wasDeleting = useRef(false)

  const detail = useQuery({
    queryKey: keys.site(id),
    queryFn: () => call(api.GET("/api/v1/sites/{id}", { params: { path: { id } } })),
    retry: (n, e) => !(isApiError(e) && e.status === 404) && n < 2,
    refetchInterval: (q) => {
      const d = q.state.data
      if (!d) return false
      if (SITE_BUSY.includes(d.site.status) || d.account.status === "provisioning") return 3000
      // The server checks pending certificates in the background.
      return d.domains?.some((x) => x.certificate?.status === "pending") ? 15_000 : false
    },
  })
  const data = detail.data
  const notFound = detail.isError && isApiError(detail.error) && detail.error.status === 404

  // A deleted site disappears once its job finishes: go back to the list.
  useEffect(() => {
    if (data?.site.status === "deleting") wasDeleting.current = true
    if (notFound && wasDeleting.current) {
      toast.success(t("deleted"))
      void qc.invalidateQueries({ queryKey: keys.sites })
      router.replace("/sites")
    }
  }, [data, notFound, qc, router, t])

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.site(id) })
    void qc.invalidateQueries({ queryKey: keys.sites })
  }
  const started = (title: string) => (res: Change) => {
    setJob({ id: res.job.id, title })
    refresh()
  }
  const onError = (e: unknown) => toast.error(errorMessage(e))

  const retry = useMutation({
    mutationFn: () => call(api.POST("/api/v1/sites/{id}/apply", { params: { path: { id } } })),
    onSuccess: started(t("job_retry")),
    onError,
  })
  const removeSite = useMutation({
    mutationFn: (confirm: string) =>
      call(api.DELETE("/api/v1/sites/{id}", { params: { path: { id } }, body: { confirm } })),
    onSuccess: (res) => {
      setDeleting(false)
      started(t("job_delete"))(res)
    },
    onError,
  })

  if (notFound) {
    return (
      <Alert>
        <AlertTitle>{t("not_found")}</AlertTitle>
        <AlertDescription>
          <Link href="/sites" className="underline">
            {t("back")}
          </Link>
        </AlertDescription>
      </Alert>
    )
  }
  if (!data) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-10 w-64" />
        <Skeleton className="h-48 w-full" />
      </div>
    )
  }

  const { site, account } = data
  const busy =
    SITE_BUSY.includes(site.status) || account.status === "provisioning" || account.status === "deleting"
  const err = account.last_error
  const errText = err
    ? te.has(err as Parameters<typeof te>[0])
      ? te(err as Parameters<typeof te>[0])
      : err
    : ""

  return (
    <div className="space-y-6">
      <div>
        <Button asChild variant="ghost" size="sm" className="-ml-2">
          <Link href="/sites">
            <ArrowLeft /> {t("back")}
          </Link>
        </Button>
      </div>
      <PageHeader
        title={site.primary_domain_display || t("no_domain")}
        description={t("subtitle", { account: site.account_name, path: site.doc_root })}
        actions={
          <>
            <PhpBadge version={site.php_version} />
            <SiteStatusBadge status={site.status} />
          </>
        }
      />

      {site.status === "error" ? (
        <Alert variant="destructive">
          <AlertTitle>{t("error_title")}</AlertTitle>
          <AlertDescription>
            <p>{errText ? t("last_error", { error: errText }) : t("error_body")}</p>
            <Button
              size="sm"
              variant="outline"
              className="mt-2"
              onClick={() => retry.mutate()}
              disabled={retry.isPending || busy}
            >
              {retry.isPending ? <Spinner /> : <RotateCcw />} {t("retry")}
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}

      {(data.domains ?? []).some((d) => d.dns?.status !== "ok") ? (
        <Alert>
          <Info />
          <AlertTitle>{t("routing_title")}</AlertTitle>
          <AlertDescription>{t("routing_body")}</AlertDescription>
        </Alert>
      ) : null}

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

      <DomainsCard
        data={data}
        busy={busy}
        onAdd={() => setAddingDomain(true)}
        onRemove={setRemoving}
        onUpload={setUploading}
        onStarted={started}
      />

      <SettingsCard data={data} busy={busy} onStarted={started(t("job_settings"))} />
      <SiteTrafficCard siteId={site.id} />

      <Card className="border-destructive/40">
        <CardHeader>
          <CardTitle>{t("delete_title")}</CardTitle>
          <CardDescription>{t("delete_desc")}</CardDescription>
          <CardAction>
            <Button variant="destructive" onClick={() => setDeleting(true)} disabled={busy}>
              <Trash2 /> {t("delete")}
            </Button>
          </CardAction>
        </CardHeader>
      </Card>

      {addingDomain ? (
        <AddDomainSheet
          siteId={id}
          onClose={() => setAddingDomain(false)}
          onStarted={(res) => {
            setAddingDomain(false)
            started(t("job_domain_add"))(res)
          }}
        />
      ) : null}
      {uploading ? (
        <UploadCertSheet
          domain={uploading}
          onClose={() => setUploading(null)}
          onStarted={(res) => {
            setUploading(null)
            started(t("job_cert_upload"))(res)
          }}
        />
      ) : null}
      <RemoveDomainDialog
        domain={removing}
        onClose={() => setRemoving(null)}
        onStarted={(res) => {
          setRemoving(null)
          started(t("job_domain_remove"))(res)
        }}
      />
      <ConfirmDestructive
        open={deleting}
        onOpenChange={setDeleting}
        title={t("confirm_delete_title", { name: site.primary_domain_display })}
        description={t("confirm_delete_body")}
        confirmText={site.primary_domain_display}
        actionLabel={t("delete")}
        pending={removeSite.isPending}
        onConfirm={() => removeSite.mutate(site.primary_domain_display)}
      />
    </div>
  )
}

function DomainsCard({
  data,
  busy,
  onAdd,
  onRemove,
  onUpload,
  onStarted,
}: {
  data: SiteDetail
  busy: boolean
  onAdd: () => void
  onRemove: (d: Domain) => void
  onUpload: (d: Domain) => void
  onStarted: (title: string) => (res: Change) => void
}) {
  const t = useTranslations("sites")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const siteKey = keys.site(data.site.id)
  const onError = (e: unknown) => toast.error(errorMessage(e))

  const check = useMutation({
    mutationFn: (d: Domain) =>
      call(api.POST("/api/v1/domains/{id}/dns-check", { params: { path: { id: d.id } } })),
    onSuccess: (d) => {
      qc.setQueryData<SiteDetail>(siteKey, (old) =>
        old ? { ...old, domains: (old.domains ?? []).map((x) => (x.id === d.id ? d : x)) } : old,
      )
      toast.success(t("dns_checked", { name: d.display_name }))
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const primary = useMutation({
    mutationFn: (d: Domain) =>
      call(api.POST("/api/v1/domains/{id}/primary", { params: { path: { id: d.id } } })),
    onSuccess: onStarted(t("job_primary")),
    onError,
  })
  const requestCert = useMutation({
    mutationFn: (d: Domain) =>
      call(api.POST("/api/v1/domains/{id}/certificate", { params: { path: { id: d.id } } })),
    onSuccess: onStarted(t("job_cert_request")),
    onError,
  })
  const removeCert = useMutation({
    mutationFn: (d: Domain) =>
      call(api.DELETE("/api/v1/domains/{id}/certificate", { params: { path: { id: d.id } } })),
    onSuccess: onStarted(t("job_cert_remove")),
    onError,
  })
  const redirect = useMutation({
    mutationFn: (d: Domain) =>
      call(
        api.PATCH("/api/v1/domains/{id}", {
          params: { path: { id: d.id } },
          body: { redirect_to_primary: !d.redirect_to_primary },
        }),
      ),
    onSuccess: onStarted(t("job_redirect")),
    onError,
  })
  const runCheck = check.mutate
  const runPrimary = primary.mutate
  const runRequestCert = requestCert.mutate
  const runRemoveCert = removeCert.mutate
  const runRedirect = redirect.mutate

  const columns = useMemo(() => {
    const h = columnHelper<Domain>()
    return h.columns([
      h.accessor((r) => `${r.display_name} ${r.name}`, {
        id: "name",
        header: () => t("col_domain"),
        cell: (c) => {
          const d = c.row.original
          return (
            <span className="flex flex-col items-start gap-1">
              <span className="flex flex-wrap items-center gap-2">
                <a
                  href={`${d.certificate?.status === "issued" || d.certificate?.status === "expiring" ? "https" : "http"}://${d.name}/`}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-medium hover:underline"
                  aria-label={t("visit", { name: d.display_name })}
                >
                  {d.display_name}
                  <ExternalLink className="text-muted-foreground size-3" aria-hidden />
                </a>
                {d.is_primary ? <Badge variant="outline">{t("primary")}</Badge> : null}
                {d.redirect_to_primary ? (
                  <Badge variant="outline" className="font-normal" data-testid="redirect-badge">
                    <CornerUpRight aria-hidden /> {t("redirects")}
                  </Badge>
                ) : null}
              </span>
              {d.display_name !== d.name ? (
                <span className="text-muted-foreground font-mono text-xs">{d.name}</span>
              ) : null}
            </span>
          )
        },
      }),
      h.display({
        id: "dns",
        header: () => t("col_dns"),
        cell: (c) => <DnsCell domain={c.row.original} />,
      }),
      h.display({
        id: "https",
        header: () => t("col_https"),
        cell: (c) => <CertCell domain={c.row.original} />,
      }),
      h.display({
        id: "actions",
        cell: (c) => {
          const d = c.row.original
          const cert = d.certificate
          const canRequest =
            !cert || (cert.source === "acme" && (cert.status === "failed" || cert.status === "expired"))
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("actions_for", { name: d.display_name })}
                >
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => runCheck(d)}>
                  <RadioTower /> {t("check_dns")}
                </DropdownMenuItem>
                {canRequest ? (
                  <DropdownMenuItem onSelect={() => runRequestCert(d)} disabled={busy}>
                    <ShieldCheck /> {cert ? t("cert_retry") : t("cert_request")}
                  </DropdownMenuItem>
                ) : null}
                <DropdownMenuItem onSelect={() => onUpload(d)} disabled={busy}>
                  <FileKey /> {cert?.source === "uploaded" ? t("cert_replace") : t("cert_upload")}
                </DropdownMenuItem>
                {cert?.source === "uploaded" ? (
                  <DropdownMenuItem onSelect={() => runRemoveCert(d)} disabled={busy}>
                    <LockKeyhole /> {t("cert_use_automatic")}
                  </DropdownMenuItem>
                ) : null}
                {!d.is_primary ? (
                  <DropdownMenuItem onSelect={() => runRedirect(d)} disabled={busy}>
                    {d.redirect_to_primary ? <Undo2 /> : <CornerUpRight />}{" "}
                    {d.redirect_to_primary ? t("redirect_off") : t("redirect_on")}
                  </DropdownMenuItem>
                ) : null}
                {!d.is_primary ? (
                  <DropdownMenuItem onSelect={() => runPrimary(d)} disabled={busy}>
                    <Star /> {t("make_primary")}
                  </DropdownMenuItem>
                ) : null}
                {!d.is_primary ? (
                  <DropdownMenuItem variant="destructive" onSelect={() => onRemove(d)} disabled={busy}>
                    <Trash2 /> {t("remove_domain")}
                  </DropdownMenuItem>
                ) : null}
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, busy, runCheck, runPrimary, runRequestCert, runRemoveCert, runRedirect, onRemove, onUpload])

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("domains_title")}</CardTitle>
        <CardDescription>{t("domains_desc")}</CardDescription>
        <CardAction>
          <Button variant="outline" onClick={onAdd} disabled={busy} data-testid="add-domain">
            <Plus /> {t("add_domain")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("domains_title")}
          columns={columns}
          data={data.domains ?? []}
          isLoading={false}
          getRowId={(r) => r.id}
          empty={{ title: t("no_domains") }}
        />
      </CardContent>
    </Card>
  )
}

function DnsCell({ domain }: { domain: Domain }) {
  const t = useTranslations("sites")
  const r = domain.dns
  const found = r ? [...(r.a ?? []), ...(r.aaaa ?? [])] : []
  const expected = r?.expected ?? []
  return (
    <span className="flex flex-col items-start gap-1 text-xs">
      <DnsBadge result={r} />
      {found.length > 0 ? (
        <span className="text-muted-foreground">{t("dns_found", { records: found.join(", ") })}</span>
      ) : null}
      {r && (r.status === "mismatch" || r.status === "missing") && expected.length > 0 ? (
        <span className="text-muted-foreground">
          {t("dns_fix", { name: domain.display_name, ips: expected.join(", ") })}
        </span>
      ) : null}
    </span>
  )
}

function CertCell({ domain }: { domain: Domain }) {
  const t = useTranslations("sites")
  const format = useFormatter()
  const c = domain.certificate
  const until = c?.not_after ? format.dateTime(new Date(c.not_after), { dateStyle: "medium" }) : ""
  return (
    <span className="flex flex-col items-start gap-1 text-xs">
      <CertBadge cert={c} />
      {c ? (
        <span className="text-muted-foreground">
          {c.source === "uploaded" ? t("cert_source_uploaded") : t("cert_source_acme")}
          {until && c.status !== "expired" ? ` · ${t("cert_valid_until", { date: until })}` : ""}
        </span>
      ) : (
        <span className="text-muted-foreground">{t("cert_none_hint")}</span>
      )}
      {c?.issuer ? (
        <span className="text-muted-foreground">{t("cert_issuer", { issuer: c.issuer })}</span>
      ) : null}
      {c?.last_error && c.status !== "issued" ? (
        <span className="text-destructive max-w-xs">{c.last_error}</span>
      ) : null}
    </span>
  )
}

function SettingsCard({
  data,
  busy,
  onStarted,
}: {
  data: SiteDetail
  busy: boolean
  onStarted: (res: Change) => void
}) {
  const t = useTranslations("sites")
  const errorMessage = useErrorMessage()
  const options = useQuery({
    queryKey: keys.siteOptions,
    queryFn: () => call(api.GET("/api/v1/sites/options")),
    staleTime: 60_000,
  })
  const { site } = data
  const current = site.php_version || STATIC_PHP
  const form = useForm<z.input<typeof siteSettingsSchema>>({
    resolver: zodResolver(siteSettingsSchema),
    values: { php_version: current, doc_root: site.doc_root },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof siteSettingsSchema>) => {
      const body: { php_version?: string; doc_root?: string } = {}
      if (v.php_version !== current) body.php_version = v.php_version === STATIC_PHP ? "" : v.php_version
      if (v.doc_root !== site.doc_root) body.doc_root = v.doc_root
      return call(api.PATCH("/api/v1/sites/{id}", { params: { path: { id: site.id } }, body }))
    },
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })

  const versions = options.data?.php_versions ?? []
  // Keep the current version selectable even if the server no longer offers it.
  const all =
    versions.includes(site.php_version) || !site.php_version ? versions : [...versions, site.php_version]
  const phpOptions = [
    ...all
      .slice()
      .reverse()
      .map((v) => ({ value: v, label: t("php_version", { version: v }) })),
    { value: STATIC_PHP, label: t("php_static_option") },
  ]

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Settings2 className="text-muted-foreground size-4" /> {t("settings_title")}
        </CardTitle>
        <CardDescription>{t("settings_desc")}</CardDescription>
      </CardHeader>
      <CardContent>
        <form
          noValidate
          onSubmit={form.handleSubmit((v) => save.mutate(siteSettingsSchema.parse(v)))}
          className="max-w-md space-y-4"
        >
          <FieldGroup>
            <SelectField
              control={form.control}
              name="php_version"
              label={t("php_label")}
              description={options.isError ? errorMessage(options.error) : t("php_change_help")}
              options={phpOptions}
              disabled={!options.isSuccess || busy}
            />
            <TextField
              control={form.control}
              name="doc_root"
              label={t("doc_root_label")}
              description={t("doc_root_change_help")}
              autoComplete="off"
            />
          </FieldGroup>
          <Button type="submit" disabled={busy || save.isPending || !form.formState.isDirty}>
            {save.isPending ? <Spinner /> : null}
            {t("save")}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}

function AddDomainSheet({
  siteId,
  onClose,
  onStarted,
}: {
  siteId: string
  onClose: () => void
  onStarted: (res: Change) => void
}) {
  const t = useTranslations("sites")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof domainAddSchema>>({
    resolver: zodResolver(domainAddSchema),
    defaultValues: { name: "", add_www: false },
  })
  const add = useMutation({
    mutationFn: (v: z.output<typeof domainAddSchema>) =>
      call(api.POST("/api/v1/sites/{id}/domains", { params: { path: { id: siteId } }, body: v })),
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("add_domain_title")}
      description={t("add_domain_desc")}
      submitLabel={t("add_domain")}
      pending={add.isPending}
      onSubmit={form.handleSubmit((v) => add.mutate(domainAddSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="name"
        label={t("domain_label")}
        description={t("domain_help")}
        placeholder="shop.example.com"
        autoComplete="off"
        autoFocus
      />
      <CheckboxField control={form.control} name="add_www" label={t("add_www_short")} />
    </SideSheetForm>
  )
}

function UploadCertSheet({
  domain,
  onClose,
  onStarted,
}: {
  domain: Domain
  onClose: () => void
  onStarted: (res: Change) => void
}) {
  const t = useTranslations("sites")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof certUploadSchema>>({
    resolver: zodResolver(certUploadSchema),
    defaultValues: { certificate: "", private_key: "" },
  })
  const upload = useMutation({
    mutationFn: (v: z.output<typeof certUploadSchema>) =>
      call(api.PUT("/api/v1/domains/{id}/certificate", { params: { path: { id: domain.id } }, body: v })),
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("cert_upload_title", { name: domain.display_name })}
      description={t("cert_upload_desc")}
      submitLabel={t("cert_upload_submit")}
      pending={upload.isPending}
      onSubmit={form.handleSubmit((v) => upload.mutate(certUploadSchema.parse(v)))}
    >
      <TextareaField
        control={form.control}
        name="certificate"
        label={t("cert_label")}
        description={t("cert_help")}
        placeholder="-----BEGIN CERTIFICATE-----"
        rows={8}
        className="font-mono text-xs"
      />
      <TextareaField
        control={form.control}
        name="private_key"
        label={t("key_label")}
        description={t("key_help")}
        placeholder="-----BEGIN PRIVATE KEY-----"
        rows={6}
        className="font-mono text-xs"
      />
    </SideSheetForm>
  )
}

function RemoveDomainDialog({
  domain,
  onClose,
  onStarted,
}: {
  domain: Domain | null
  onClose: () => void
  onStarted: (res: Change) => void
}) {
  const t = useTranslations("sites")
  const errorMessage = useErrorMessage()
  const remove = useMutation({
    mutationFn: (d: Domain) => call(api.DELETE("/api/v1/domains/{id}", { params: { path: { id: d.id } } })),
    onSuccess: onStarted,
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <ConfirmDestructive
      open={domain !== null}
      onOpenChange={(o) => !o && onClose()}
      title={t("confirm_remove_domain_title", { name: domain?.display_name ?? "" })}
      description={t("confirm_remove_domain_body")}
      actionLabel={t("remove_domain")}
      pending={remove.isPending}
      onConfirm={() => domain && remove.mutate(domain)}
    />
  )
}
