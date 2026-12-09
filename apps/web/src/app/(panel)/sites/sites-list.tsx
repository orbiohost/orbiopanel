"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent } from "@orbiopanel/ui/components/card"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@orbiopanel/ui/components/empty"
import { useMutation, useQuery } from "@tanstack/react-query"
import { Globe, Plus } from "lucide-react"
import Link from "next/link"
import { useRouter } from "next/navigation"
import { useTranslations } from "next-intl"
import { useEffect, useMemo, useState } from "react"
import { useForm, useWatch } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { CheckboxField, SelectField, TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData, type HostingAccount, type Site } from "@/lib/queries"
import { domainInput, siteCreateSchema, STATIC_PHP } from "@/lib/schemas"

import { PhpBadge, SITE_BUSY, SiteStatusBadge } from "./site-ui"

type FormIn = z.input<typeof siteCreateSchema>

export function SitesList() {
  const t = useTranslations("sites")
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const me = useMeData()
  const [creating, setCreating] = useState(false)

  const list = useQuery({
    queryKey: keys.sites,
    queryFn: () => call(api.GET("/api/v1/sites")),
    refetchInterval: (q) =>
      (q.state.data?.items ?? []).some((s) => SITE_BUSY.includes(s.status)) ? 3000 : false,
  })
  const accounts = useQuery({ queryKey: keys.accounts, queryFn: () => call(api.GET("/api/v1/accounts")) })
  // Memoised so the create form's effects do not re-run on every render.
  const usable = useMemo(
    () => (accounts.data?.items ?? []).filter((a) => a.desired_status !== "deleted"),
    [accounts.data],
  )
  const noAccounts = accounts.isSuccess && usable.length === 0

  const columns = useMemo(() => {
    const h = columnHelper<Site>()
    return h.columns([
      h.accessor((r) => `${r.primary_domain_display} ${r.primary_domain}`, {
        id: "domain",
        header: () => t("col_site"),
        cell: (c) => {
          const s = c.row.original
          return (
            <span className="flex flex-col">
              <Link href={`/sites/${s.id}`} className="font-medium hover:underline">
                {s.primary_domain_display || t("no_domain")}
              </Link>
              {s.domain_count > 1 ? (
                <span className="text-muted-foreground text-xs">
                  {t("more_domains", { count: s.domain_count - 1 })}
                </span>
              ) : null}
            </span>
          )
        },
      }),
      h.accessor("account_name", {
        header: () => t("col_account"),
        cell: (c) => <span className="font-mono text-xs">{c.getValue()}</span>,
      }),
      h.accessor("php_version", {
        header: () => t("col_php"),
        cell: (c) => <PhpBadge version={c.getValue()} />,
      }),
      h.accessor("status", {
        header: () => t("col_status"),
        cell: (c) => <SiteStatusBadge status={c.getValue()} />,
      }),
      h.accessor("created_at", {
        header: () => t("col_created"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
    ])
  }, [t])

  return (
    <>
      <PageHeader
        title={tn("sites")}
        description={td("sites")}
        actions={
          <Button
            onClick={() => setCreating(true)}
            disabled={!accounts.isSuccess || noAccounts}
            data-testid="new-site"
          >
            <Plus /> {t("new")}
          </Button>
        }
      />
      {noAccounts ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Globe />
              </EmptyMedia>
              <EmptyTitle>{t("no_accounts_title")}</EmptyTitle>
              <EmptyDescription>
                {me.role === "admin" ? t("no_accounts_admin") : t("no_accounts_user")}
              </EmptyDescription>
            </EmptyHeader>
            {me.role === "admin" ? (
              <EmptyContent>
                <Button asChild variant="outline">
                  <Link href="/settings/hosting-accounts">{t("go_to_accounts")}</Link>
                </Button>
              </EmptyContent>
            ) : null}
          </Empty>
        </div>
      ) : (
        <Card>
          <CardContent>
            <DataTable
              label={tn("sites")}
              columns={columns}
              data={list.data?.items ?? undefined}
              isLoading={list.isPending}
              getRowId={(r) => r.id}
              empty={{ title: t("empty"), description: t("empty_hint") }}
            />
          </CardContent>
        </Card>
      )}
      {creating ? <CreateSiteSheet accounts={usable} onClose={() => setCreating(false)} /> : null}
    </>
  )
}

function CreateSiteSheet({ accounts, onClose }: { accounts: HostingAccount[]; onClose: () => void }) {
  const t = useTranslations("sites")
  const errorMessage = useErrorMessage()
  const router = useRouter()
  const options = useQuery({
    queryKey: keys.siteOptions,
    queryFn: () => call(api.GET("/api/v1/sites/options")),
    staleTime: 60_000,
  })
  const versions = useMemo(() => options.data?.php_versions ?? [], [options.data])

  const form = useForm<FormIn>({
    resolver: zodResolver(siteCreateSchema),
    defaultValues: {
      account_id: accounts[0]?.id ?? "",
      domain: "",
      add_www: true,
      php_version: "",
      doc_root: "",
    },
  })
  const accountId = useWatch({ control: form.control, name: "account_id" })
  const domain = useWatch({ control: form.control, name: "domain" })

  // Default the PHP version to the chosen account's default, once the
  // versions are known.
  useEffect(() => {
    if (!versions.length) return
    const def = accounts.find((a) => a.id === accountId)?.php_default
    const fallback = versions.at(-1) ?? STATIC_PHP
    form.setValue("php_version", def && versions.includes(def) ? def : fallback)
  }, [accountId, versions, accounts, form])

  const create = useMutation({
    mutationFn: (v: z.output<typeof siteCreateSchema>) =>
      call(
        api.POST("/api/v1/accounts/{id}/sites", {
          params: { path: { id: v.account_id } },
          body: {
            domain: v.domain,
            add_www: v.add_www,
            php_version: v.php_version === STATIC_PHP ? "" : v.php_version,
            ...(v.doc_root ? { doc_root: v.doc_root } : {}),
          },
        }),
      ),
    onSuccess: (res) => {
      toast.success(t("created", { name: res.site.primary_domain_display }))
      onClose()
      router.push(`/sites/${res.site.id}?job=${res.job.id}`)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const phpOptions = [
    ...versions
      .slice()
      .reverse()
      .map((v) => ({ value: v, label: t("php_version", { version: v }) })),
    { value: STATIC_PHP, label: t("php_static_option") },
  ]
  const parsedDomain = domainInput.safeParse(domain)
  const shownDomain = parsedDomain.success ? parsedDomain.data.toLowerCase() : "example.com"

  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("create_title")}
      description={t("create_desc")}
      submitLabel={t("create_submit")}
      pending={create.isPending}
      onSubmit={form.handleSubmit((v) => create.mutate(siteCreateSchema.parse(v)))}
    >
      {accounts.length > 1 ? (
        <SelectField
          control={form.control}
          name="account_id"
          label={t("account_label")}
          options={accounts.map((a) => ({ value: a.id, label: a.name }))}
        />
      ) : null}
      <TextField
        control={form.control}
        name="domain"
        label={t("domain_label")}
        description={t("domain_help")}
        placeholder="example.com"
        autoComplete="off"
        autoFocus
      />
      <CheckboxField
        control={form.control}
        name="add_www"
        label={t("add_www_label", { domain: shownDomain })}
      />
      <SelectField
        control={form.control}
        name="php_version"
        label={t("php_label")}
        description={options.isError ? errorMessage(options.error) : t("php_help")}
        options={phpOptions}
        disabled={!options.isSuccess}
      />
      <TextField
        control={form.control}
        name="doc_root"
        label={t("doc_root_label")}
        description={t("doc_root_help", { path: `sites/${shownDomain}/public` })}
        placeholder={`sites/${shownDomain}/public`}
        autoComplete="off"
      />
    </SideSheetForm>
  )
}
