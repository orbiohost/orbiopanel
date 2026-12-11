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
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowLeft, Copy, ExternalLink, MoreHorizontal, Plus, RefreshCw } from "lucide-react"
import { useFormatter, useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { CheckboxField, TextareaField, TextField } from "@/components/form-field"
import { JobProgress } from "@/components/job-progress/job-progress"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type MailAlias, type MailDomain, type Mailbox } from "@/lib/queries"
import { mailAliasSchema, mailboxEditSchema, mailboxSchema, splitAddresses } from "@/lib/schemas"

import { RestoreMailboxDialog } from "./restore-mailbox"

const MB = 1024 * 1024

export function MailDomainDetail({
  domainId,
  accountId,
  readOnly,
  onBack,
}: {
  domainId: string
  accountId: string
  readOnly: boolean
  onBack: () => void
}) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const detail = useQuery({
    queryKey: keys.mailDomain(domainId),
    queryFn: () => call(api.GET("/api/v1/mail/domains/{id}", { params: { path: { id: domainId } } })),
  })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.mailDomain(domainId) })
    void qc.invalidateQueries({ queryKey: keys.mailDomains(accountId) })
  }
  const d = detail.data
  return (
    <div className="space-y-4">
      <Button variant="ghost" size="sm" onClick={onBack}>
        <ArrowLeft /> {t("back")}
      </Button>
      {detail.isError ? (
        <Alert variant="destructive">
          <AlertTitle>{errorMessage(detail.error)}</AlertTitle>
        </Alert>
      ) : !d ? (
        <Skeleton className="h-48 w-full" />
      ) : (
        <>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <h2 className="text-xl font-semibold" data-testid="mail-domain-name">
              {d.domain.name}
            </h2>
            {d.webmail_url ? (
              <Button asChild variant="outline" size="sm">
                <a href={d.webmail_url} target="_blank" rel="noopener noreferrer">
                  <ExternalLink /> {t("webmail")}
                </a>
              </Button>
            ) : null}
          </div>
          {d.domain.verified ? null : (
            <VerifyCard domain={d.domain} hostname={d.hostname} readOnly={readOnly} onVerified={refresh} />
          )}
          <MailboxesCard
            domain={d.domain}
            mailboxes={d.mailboxes ?? []}
            readOnly={readOnly}
            onChanged={refresh}
          />
          <AliasesCard domain={d.domain} aliases={d.aliases ?? []} readOnly={readOnly} onChanged={refresh} />
          <DNSCard domainId={domainId} readOnly={readOnly} />
          <ClientCard hostname={d.hostname} />
        </>
      )}
    </div>
  )
}

function CopyButton({ value, label }: { value: string; label: string }) {
  const t = useTranslations("email")
  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      aria-label={t("copy", { what: label })}
      onClick={() => void navigator.clipboard.writeText(value).then(() => toast.success(t("copied")))}
    >
      <Copy />
    </Button>
  )
}

function VerifyCard({
  domain,
  hostname,
  readOnly,
  onVerified,
}: {
  domain: MailDomain
  hostname: string
  readOnly: boolean
  onVerified: () => void
}) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const verify = useMutation({
    mutationFn: () =>
      call(api.POST("/api/v1/mail/domains/{id}/verify", { params: { path: { id: domain.id } } })),
    onSuccess: () => {
      toast.success(t("verified"))
      onVerified()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Card data-testid="verify-card">
      <CardHeader>
        <CardTitle>
          <h2>{t("verify_title")}</h2>
        </CardTitle>
        <CardDescription>{t("verify_desc", { host: hostname, name: domain.name })}</CardDescription>
        <CardAction>
          <Button onClick={() => verify.mutate()} disabled={readOnly || verify.isPending}>
            {t("verify_check")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="flex items-start gap-2">
        <code className="bg-muted min-w-0 flex-1 rounded-md px-2 py-1.5 font-mono text-xs break-all">
          {domain.verify_token}
        </code>
        <CopyButton value={domain.verify_token} label={t("verify_record")} />
      </CardContent>
    </Card>
  )
}

type CardProps = { domain: MailDomain; readOnly: boolean; onChanged: () => void }

function MailboxesCard({ domain, mailboxes, readOnly, onChanged }: CardProps & { mailboxes: Mailbox[] }) {
  const t = useTranslations("email")
  const f = useFormatter()
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const [editing, setEditing] = useState<Mailbox | "new" | null>(null)
  const [removing, setRemoving] = useState<Mailbox | null>(null)
  const [restoring, setRestoring] = useState<Mailbox | null>(null)
  const [job, setJob] = useState<{ id: string; address: string } | null>(null)
  const remove = useMutation({
    mutationFn: (m: Mailbox) =>
      withReauth(() => call(api.DELETE("/api/v1/mail/mailboxes/{id}", { params: { path: { id: m.id } } }))),
    onSuccess: () => {
      toast.success(t("mailbox_deleted"))
      setRemoving(null)
      onChanged()
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })
  const columns = useMemo(() => {
    const h = columnHelper<Mailbox>()
    return h.columns([
      h.accessor("address", {
        header: () => t("col_address"),
        cell: (c) => (
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-medium break-all">{c.getValue()}</span>
            {c.row.original.enabled ? null : <Badge variant="secondary">{t("sign_in_off")}</Badge>}
          </span>
        ),
      }),
      h.accessor("used_bytes", {
        header: () => t("col_used"),
        cell: (c) => {
          const used = c.getValue()
          const quota = f.number(c.row.original.quota_mb)
          return used === undefined
            ? t("used_unknown", { quota })
            : t("used_of", { used: f.number(used / MB, { maximumFractionDigits: 1 }), quota })
        },
      }),
      h.display({
        id: "actions",
        cell: (c) => (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                aria-label={t("actions_for", { name: c.row.original.address })}
                disabled={readOnly}
              >
                <MoreHorizontal />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => setEditing(c.row.original)}>{t("edit")}</DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setRestoring(c.row.original)}>
                {t("restore")}
              </DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(c.row.original)}>
                {t("delete_mailbox")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ),
      }),
    ])
  }, [t, f, readOnly])
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("mailboxes_title")}</h2>
        </CardTitle>
        <CardDescription>{t("mailboxes_desc")}</CardDescription>
        <CardAction>
          <Button onClick={() => setEditing("new")} disabled={readOnly} data-testid="add-mailbox">
            <Plus /> {t("add_mailbox")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-4">
        {job ? (
          <div className="space-y-2 rounded-xl border p-4">
            <div className="flex items-center justify-between gap-2">
              <h3 className="font-medium break-all">{t("restore_job", { address: job.address })}</h3>
              <Button variant="ghost" size="sm" onClick={() => setJob(null)}>
                {t("hide")}
              </Button>
            </div>
            <JobProgress
              key={job.id}
              jobId={job.id}
              onDone={(status) => {
                onChanged()
                if (status === "succeeded") toast.success(t("restore_done"))
                else toast.error(t("restore_failed"))
              }}
            />
          </div>
        ) : null}
        <DataTable
          label={t("mailboxes_title")}
          columns={columns}
          data={mailboxes}
          getRowId={(m) => m.id}
          searchPlaceholder={t("search_mailboxes")}
          empty={{ title: t("no_mailboxes") }}
        />
      </CardContent>
      {editing === "new" ? (
        <NewMailboxSheet domain={domain} onClose={() => setEditing(null)} onSaved={onChanged} />
      ) : editing ? (
        <EditMailboxSheet mailbox={editing} onClose={() => setEditing(null)} onSaved={onChanged} />
      ) : null}
      {restoring ? (
        <RestoreMailboxDialog
          mailbox={restoring}
          accountId={domain.account_id}
          onClose={() => setRestoring(null)}
          onStarted={(id) => {
            setJob({ id, address: restoring.address })
            setRestoring(null)
          }}
        />
      ) : null}
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("delete_mailbox_title")}
        description={t("delete_mailbox_desc", { address: removing?.address ?? "" })}
        confirmText={removing?.address}
        actionLabel={t("delete_mailbox")}
        pending={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </Card>
  )
}

function NewMailboxSheet({
  domain,
  onClose,
  onSaved,
}: {
  domain: MailDomain
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof mailboxSchema>>({
    resolver: zodResolver(mailboxSchema),
    defaultValues: { local: "", password: "", quota_mb: "1024" },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof mailboxSchema>) =>
      call(
        api.POST("/api/v1/mail/domains/{id}/mailboxes", {
          params: { path: { id: domain.id } },
          body: { ...v, quota_mb: Number(v.quota_mb) },
        }),
      ),
    onSuccess: () => {
      toast.success(t("mailbox_created"))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("add_mailbox")}
      description={t("new_mailbox_desc", { name: domain.name })}
      submitLabel={t("add_mailbox")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(mailboxSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="local"
        label={t("local_label")}
        description={t("local_help", { name: domain.name })}
        autoComplete="off"
        autoFocus
      />
      <TextField
        control={form.control}
        name="password"
        type="password"
        label={t("password_label")}
        description={t("password_help")}
        autoComplete="new-password"
      />
      <TextField
        control={form.control}
        name="quota_mb"
        label={t("quota_label")}
        description={t("quota_help")}
        inputMode="numeric"
      />
    </SideSheetForm>
  )
}

function EditMailboxSheet({
  mailbox,
  onClose,
  onSaved,
}: {
  mailbox: Mailbox
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof mailboxEditSchema>>({
    resolver: zodResolver(mailboxEditSchema),
    defaultValues: { password: "", quota_mb: String(mailbox.quota_mb), enabled: mailbox.enabled },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof mailboxEditSchema>) =>
      call(
        api.PUT("/api/v1/mail/mailboxes/{id}", {
          params: { path: { id: mailbox.id } },
          body: {
            quota_mb: Number(v.quota_mb),
            enabled: v.enabled,
            ...(v.password ? { password: v.password } : {}),
          },
        }),
      ),
    onSuccess: () => {
      toast.success(t("mailbox_saved"))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("edit_mailbox")}
      description={mailbox.address}
      submitLabel={t("save")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(mailboxEditSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="password"
        type="password"
        label={t("new_password_label")}
        description={t("new_password_help")}
        autoComplete="new-password"
      />
      <TextField
        control={form.control}
        name="quota_mb"
        label={t("quota_label")}
        description={t("quota_help")}
        inputMode="numeric"
      />
      <CheckboxField
        control={form.control}
        name="enabled"
        label={t("enabled_label")}
        description={t("enabled_help")}
      />
    </SideSheetForm>
  )
}

function AliasesCard({ domain, aliases, readOnly, onChanged }: CardProps & { aliases: MailAlias[] }) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const [editing, setEditing] = useState<MailAlias | "new" | null>(null)
  const [removing, setRemoving] = useState<MailAlias | null>(null)
  const remove = useMutation({
    mutationFn: (a: MailAlias) =>
      call(api.DELETE("/api/v1/mail/aliases/{id}", { params: { path: { id: a.id } } })),
    onSuccess: () => {
      toast.success(t("alias_deleted"))
      setRemoving(null)
      onChanged()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const columns = useMemo(() => {
    const h = columnHelper<MailAlias>()
    const address = (a: MailAlias) => `${a.local}@${domain.name}`
    return h.columns([
      h.accessor((a) => address(a), {
        id: "address",
        header: () => t("col_address"),
        cell: (c) => (
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-medium break-all">{c.getValue()}</span>
            {c.row.original.local === "*" ? <Badge variant="outline">{t("catch_all")}</Badge> : null}
          </span>
        ),
      }),
      h.accessor((a) => (a.destinations ?? []).join(", "), {
        id: "destinations",
        header: () => t("col_destinations"),
        cell: (c) => <span className="break-all">{c.getValue()}</span>,
      }),
      h.display({
        id: "actions",
        cell: (c) => (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                aria-label={t("actions_for", { name: address(c.row.original) })}
                disabled={readOnly}
              >
                <MoreHorizontal />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => setEditing(c.row.original)}>{t("edit")}</DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(c.row.original)}>
                {t("delete_alias")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ),
      }),
    ])
  }, [t, domain.name, readOnly])
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("aliases_title")}</h2>
        </CardTitle>
        <CardDescription>{t("aliases_desc")}</CardDescription>
        <CardAction>
          <Button
            variant="outline"
            onClick={() => setEditing("new")}
            disabled={readOnly}
            data-testid="add-alias"
          >
            <Plus /> {t("add_alias")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("aliases_title")}
          columns={columns}
          data={aliases}
          getRowId={(a) => a.id}
          searchPlaceholder={t("search_aliases")}
          empty={{ title: t("no_aliases") }}
        />
      </CardContent>
      {editing ? (
        <AliasSheet
          domain={domain}
          alias={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={onChanged}
        />
      ) : null}
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("delete_alias_title")}
        description={t("delete_alias_desc", { address: removing ? `${removing.local}@${domain.name}` : "" })}
        actionLabel={t("delete_alias")}
        pending={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </Card>
  )
}

function AliasSheet({
  domain,
  alias,
  onClose,
  onSaved,
}: {
  domain: MailDomain
  alias?: MailAlias
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof mailAliasSchema>>({
    resolver: zodResolver(mailAliasSchema),
    defaultValues: { local: alias?.local ?? "", destinations: (alias?.destinations ?? []).join("\n") },
  })
  const save = useMutation({
    mutationFn: (v: z.output<typeof mailAliasSchema>) => {
      const destinations = splitAddresses(v.destinations)
      return alias
        ? call(
            api.PUT("/api/v1/mail/aliases/{id}", {
              params: { path: { id: alias.id } },
              body: { destinations },
            }),
          )
        : call(
            api.POST("/api/v1/mail/domains/{id}/aliases", {
              params: { path: { id: domain.id } },
              body: { local: v.local, destinations },
            }),
          )
    },
    onSuccess: () => {
      toast.success(alias ? t("alias_saved") : t("alias_created"))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={alias ? t("edit_alias") : t("add_alias")}
      description={alias ? `${alias.local}@${domain.name}` : t("new_alias_desc", { name: domain.name })}
      submitLabel={alias ? t("save") : t("add_alias")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(mailAliasSchema.parse(v)))}
    >
      {alias ? null : (
        <TextField
          control={form.control}
          name="local"
          label={t("local_label")}
          description={t("alias_local_help", { name: domain.name })}
          autoComplete="off"
          autoFocus
        />
      )}
      <TextareaField
        control={form.control}
        name="destinations"
        label={t("destinations_label")}
        description={t("destinations_help")}
        rows={4}
      />
    </SideSheetForm>
  )
}

function DNSCard({ domainId, readOnly }: { domainId: string; readOnly: boolean }) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const dns = useQuery({
    queryKey: keys.mailDNS(domainId),
    queryFn: () => call(api.GET("/api/v1/mail/domains/{id}/dns", { params: { path: { id: domainId } } })),
  })
  const add = useMutation({
    mutationFn: () => call(api.POST("/api/v1/mail/domains/{id}/dns", { params: { path: { id: domainId } } })),
    onSuccess: (r) => {
      toast.success(t("dns_added", { count: r.added }))
      void qc.invalidateQueries({ queryKey: keys.mailDNS(domainId) })
      void qc.invalidateQueries({ queryKey: ["dns"] })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const records = dns.data?.records ?? []
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("dns_title")}</h2>
        </CardTitle>
        <CardDescription>{dns.data?.zone_id ? t("dns_desc_zone") : t("dns_desc")}</CardDescription>
        <CardAction className="flex gap-2">
          <Button variant="outline" onClick={() => void dns.refetch()} disabled={dns.isFetching}>
            <RefreshCw /> {t("dns_check")}
          </Button>
          {dns.data?.zone_id ? (
            <Button onClick={() => add.mutate()} disabled={readOnly || add.isPending}>
              {t("dns_add")}
            </Button>
          ) : null}
        </CardAction>
      </CardHeader>
      <CardContent>
        {dns.isError ? (
          <p className="text-destructive text-sm">{errorMessage(dns.error)}</p>
        ) : dns.isPending ? (
          <Skeleton className="h-32 w-full" />
        ) : (
          <ul className="divide-y">
            {records.map((r) => (
              <li
                key={r.purpose}
                className="space-y-2 py-3 first:pt-0 last:pb-0"
                data-testid={`dns-${r.purpose}`}
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{t(`dns_${r.purpose}`)}</span>
                  <Badge variant={r.status === "ok" ? "outline" : "secondary"} data-status={r.status}>
                    {t(`dns_status_${r.status}`)}
                  </Badge>
                </div>
                <div className="text-muted-foreground font-mono text-xs break-all">
                  {r.name} · {r.type}
                  {r.priority !== undefined ? ` · ${r.priority}` : ""}
                </div>
                <div className="flex items-start gap-2">
                  <code className="bg-muted min-w-0 flex-1 rounded-md px-2 py-1.5 font-mono text-xs break-all">
                    {r.content}
                  </code>
                  <CopyButton value={r.content} label={t(`dns_${r.purpose}`)} />
                </div>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}

function ClientCard({ hostname }: { hostname: string }) {
  const t = useTranslations("email")
  if (!hostname) return null
  const rows = [
    { label: t("client_imap"), value: t("client_tls", { host: hostname, port: "993" }) },
    { label: t("client_smtp"), value: t("client_tls", { host: hostname, port: "465" }) },
    { label: t("client_smtp_alt"), value: t("client_starttls", { host: hostname, port: "587" }) },
    { label: t("client_user"), value: t("client_user_value") },
  ]
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("client_title")}</h2>
        </CardTitle>
        <CardDescription>{t("client_desc")}</CardDescription>
      </CardHeader>
      <CardContent>
        <Alert>
          <AlertDescription>
            <dl className="grid w-full gap-x-6 gap-y-2 sm:grid-cols-[auto_1fr]">
              {rows.map((r) => (
                <div key={r.label} className="contents">
                  <dt className="text-foreground font-medium">{r.label}</dt>
                  <dd className="break-all">{r.value}</dd>
                </div>
              ))}
            </dl>
          </AlertDescription>
        </Alert>
      </CardContent>
    </Card>
  )
}
