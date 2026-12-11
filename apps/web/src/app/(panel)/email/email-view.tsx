"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import { Badge } from "@orbiopanel/ui/components/badge"
import { Button } from "@orbiopanel/ui/components/button"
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
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Mail, MoreHorizontal, Plus } from "lucide-react"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { CheckboxField, TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type HostingAccount, type MailDomain } from "@/lib/queries"
import { mailDomainSchema } from "@/lib/schemas"

import { MailDomainDetail } from "./mail-domain"

export function EmailView() {
  const t = useTranslations("email")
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
  const domainId = params.get("domain")
  const go = (q: Record<string, string>) => router.push(`${pathname}?${new URLSearchParams(q).toString()}`)
  const readOnly = account?.status === "suspended" || account?.desired_status === "suspended"

  return (
    <>
      <PageHeader title={tn("email")} description={td("email")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Mail />
              </EmptyMedia>
              <EmptyTitle>{t("no_accounts_title")}</EmptyTitle>
              <EmptyDescription>{t("no_accounts_desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : account && domainId ? (
        <MailDomainDetail
          key={domainId}
          domainId={domainId}
          accountId={account.id}
          readOnly={readOnly}
          onBack={() => go({ account: account.id })}
        />
      ) : account ? (
        <>
          {usable.length > 1 ? (
            <div className="mb-4 flex justify-end">
              <Select value={account.id} onValueChange={(id) => go({ account: id })}>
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
          <AccountDomains
            key={account.id}
            account={account}
            readOnly={readOnly}
            onOpen={(id) => go({ account: account.id, domain: id })}
          />
        </>
      ) : null}
    </>
  )
}

function AccountDomains({
  account,
  readOnly,
  onOpen,
}: {
  account: HostingAccount
  readOnly: boolean
  onOpen: (id: string) => void
}) {
  const t = useTranslations("email")
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const qc = useQueryClient()
  const [adding, setAdding] = useState(false)
  const [removing, setRemoving] = useState<MailDomain | null>(null)
  const domains = useQuery({
    queryKey: keys.mailDomains(account.id),
    queryFn: () =>
      call(api.GET("/api/v1/accounts/{id}/mail/domains", { params: { path: { id: account.id } } })),
  })
  const refresh = () => void qc.invalidateQueries({ queryKey: keys.mailDomains(account.id) })
  const remove = useMutation({
    mutationFn: (d: MailDomain) =>
      withReauth(() => call(api.DELETE("/api/v1/mail/domains/{id}", { params: { path: { id: d.id } } }))),
    onSuccess: () => {
      toast.success(t("domain_deleted"))
      setRemoving(null)
      refresh()
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })
  const data = domains.data
  const off = data ? !data.enabled : false
  const atLimit = data ? (data.items?.length ?? 0) >= data.limit : false

  const columns = useMemo(() => {
    const h = columnHelper<MailDomain>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_domain"),
        cell: (c) => (
          <button
            type="button"
            className="font-medium underline-offset-4 hover:underline"
            onClick={() => onOpen(c.row.original.id)}
          >
            {c.getValue()}
          </button>
        ),
      }),
      h.accessor("verified", {
        header: () => t("col_status"),
        cell: (c) =>
          c.getValue() ? (
            <Badge variant="outline">{t("status_active")}</Badge>
          ) : (
            <Badge variant="secondary">{t("status_unverified")}</Badge>
          ),
      }),
      h.accessor("mailboxes", { header: () => t("col_mailboxes") }),
      h.accessor("aliases", { header: () => t("col_aliases") }),
      h.display({
        id: "actions",
        cell: (c) => (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                aria-label={t("actions_for", { name: c.row.original.name })}
              >
                <MoreHorizontal />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => onOpen(c.row.original.id)}>{t("open")}</DropdownMenuItem>
              <DropdownMenuItem
                variant="destructive"
                disabled={readOnly}
                onSelect={() => setRemoving(c.row.original)}
              >
                {t("delete_domain")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ),
      }),
    ])
  }, [t, onOpen, readOnly])

  return (
    <div className="space-y-4">
      {off ? (
        <Alert>
          <Mail />
          <AlertTitle>{t("off_title")}</AlertTitle>
          <AlertDescription>{t("off_desc")}</AlertDescription>
        </Alert>
      ) : null}
      {domains.isError ? (
        <Alert variant="destructive">
          <AlertTitle>{errorMessage(domains.error)}</AlertTitle>
        </Alert>
      ) : null}
      <DataTable
        label={t("domains_label")}
        columns={columns}
        data={data?.items ?? undefined}
        getRowId={(d) => d.id}
        isLoading={domains.isPending}
        searchPlaceholder={t("search_domains")}
        toolbar={
          <Button
            onClick={() => setAdding(true)}
            disabled={!data || off || readOnly || atLimit}
            data-testid="add-mail-domain"
          >
            <Plus /> {t("add_domain")}
          </Button>
        }
        empty={{ title: t("empty_title"), description: t("empty_desc"), icon: <Mail /> }}
      />
      {adding ? (
        <AddDomainDialog
          accountId={account.id}
          onClose={() => setAdding(false)}
          onCreated={(id) => {
            refresh()
            onOpen(id)
          }}
        />
      ) : null}
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("delete_domain_title")}
        description={t("delete_domain_desc", {
          name: removing?.name ?? "",
          count: removing?.mailboxes ?? 0,
        })}
        confirmText={removing?.name}
        actionLabel={t("delete_domain")}
        pending={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </div>
  )
}

function AddDomainDialog({
  accountId,
  onClose,
  onCreated,
}: {
  accountId: string
  onClose: () => void
  onCreated: (id: string) => void
}) {
  const t = useTranslations("email")
  const tc = useTranslations("common")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof mailDomainSchema>>({
    resolver: zodResolver(mailDomainSchema),
    defaultValues: { name: "", dns: true },
  })
  const create = useMutation({
    mutationFn: (v: z.output<typeof mailDomainSchema>) =>
      call(api.POST("/api/v1/accounts/{id}/mail/domains", { params: { path: { id: accountId } }, body: v })),
    onSuccess: (d) => {
      toast.success(t("domain_created"))
      onClose()
      onCreated(d.domain.id)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form noValidate onSubmit={form.handleSubmit((v) => create.mutate(mailDomainSchema.parse(v)))}>
          <DialogHeader>
            <DialogTitle>{t("add_domain")}</DialogTitle>
            <DialogDescription>{t("add_domain_desc")}</DialogDescription>
          </DialogHeader>
          <div className="my-4 space-y-4">
            <TextField
              control={form.control}
              name="name"
              label={t("domain_label")}
              placeholder="example.com"
              autoComplete="off"
              autoFocus
            />
            <CheckboxField
              control={form.control}
              name="dns"
              label={t("add_dns_label")}
              description={t("add_dns_help")}
            />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {tc("cancel")}
            </Button>
            <Button type="submit" disabled={create.isPending}>
              {t("add_domain")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
