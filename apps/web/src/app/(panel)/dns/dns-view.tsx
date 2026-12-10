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
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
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
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowLeft, FileUp, MoreHorizontal, Network, Plus } from "lucide-react"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useId, useMemo, useState } from "react"
import { useForm, useWatch } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { CheckboxField, TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type DNSRecord, type DNSZone, type HostingAccount } from "@/lib/queries"
import { dnsRecordSchema, dnsZoneSchema } from "@/lib/schemas"

import { DNSSECCard, ImportZoneDialog } from "./dns-extras"

const TYPES = ["A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA", "NS"] as const

function readOnly(a: HostingAccount): boolean {
  return a.status === "suspended" || a.desired_status === "suspended"
}

export function DNSView() {
  const t = useTranslations("dns")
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
  const zoneId = params.get("zone")
  const go = (q: Record<string, string>) => router.push(`${pathname}?${new URLSearchParams(q).toString()}`)

  return (
    <>
      <PageHeader title={tn("dns")} description={td("dns")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Network />
              </EmptyMedia>
              <EmptyTitle>{t("no_accounts_title")}</EmptyTitle>
              <EmptyDescription>{t("no_accounts_desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : account && zoneId ? (
        <ZoneDetail
          key={zoneId}
          zoneId={zoneId}
          account={account}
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
          <AccountZones
            key={account.id}
            account={account}
            onOpen={(z) => go({ account: account.id, zone: z.id })}
          />
        </>
      ) : null}
    </>
  )
}

function AccountZones({ account, onOpen }: { account: HostingAccount; onOpen: (z: DNSZone) => void }) {
  const t = useTranslations("dns")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [adding, setAdding] = useState(false)
  const [removing, setRemoving] = useState<DNSZone | null>(null)
  const zones = useQuery({
    queryKey: keys.dnsZones(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/dns/zones", { params: { path: { id: account.id } } })),
  })
  const remove = useMutation({
    mutationFn: (z: DNSZone) =>
      call(api.DELETE("/api/v1/dns/zones/{id}", { params: { path: { id: z.id } } })),
    onSuccess: () => {
      toast.success(t("zone_deleted"))
      setRemoving(null)
      void qc.invalidateQueries({ queryKey: keys.dnsZones(account.id) })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const data = zones.data
  const off = data ? !data.enabled : false
  const atLimit = data ? (data.items?.length ?? 0) >= data.limit : false

  const columns = useMemo(() => {
    const h = columnHelper<DNSZone>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_zone"),
        cell: (c) => (
          <button
            type="button"
            className="font-medium underline-offset-4 hover:underline"
            onClick={() => onOpen(c.row.original)}
          >
            {c.getValue()}
          </button>
        ),
      }),
      h.accessor("records", { header: () => t("col_records") }),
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
              <DropdownMenuItem onSelect={() => onOpen(c.row.original)}>{t("open")}</DropdownMenuItem>
              <DropdownMenuItem
                variant="destructive"
                disabled={ro}
                onSelect={() => setRemoving(c.row.original)}
              >
                {t("delete_zone")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ),
      }),
    ])
  }, [t, onOpen, ro])

  return (
    <div className="space-y-4">
      {off ? (
        <Alert>
          <Network />
          <AlertTitle>{t("off_title")}</AlertTitle>
          <AlertDescription>{t("off_desc")}</AlertDescription>
        </Alert>
      ) : null}
      {data && data.enabled && (data.nameservers?.length ?? 0) > 0 ? (
        <Nameservers names={data.nameservers ?? []} />
      ) : null}
      <DataTable
        label={t("zones_label")}
        columns={columns}
        data={data?.items ?? undefined}
        getRowId={(z) => z.id}
        isLoading={zones.isPending}
        searchPlaceholder={t("search")}
        toolbar={
          <Button
            onClick={() => setAdding(true)}
            disabled={!data || off || ro || atLimit}
            data-testid="add-zone"
          >
            <Plus /> {t("add_zone")}
          </Button>
        }
        empty={{ title: t("empty_title"), description: t("empty_desc"), icon: <Network /> }}
      />
      {adding ? (
        <AddZoneDialog
          account={account}
          serverIPs={data?.server_ips ?? []}
          onClose={() => setAdding(false)}
          onCreated={(z) => {
            void qc.invalidateQueries({ queryKey: keys.dnsZones(account.id) })
            onOpen(z)
          }}
        />
      ) : null}
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("delete_zone_title")}
        description={t("delete_zone_desc", { name: removing?.name ?? "" })}
        confirmText={removing?.name}
        actionLabel={t("delete_zone")}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </div>
  )
}

function Nameservers({ names }: { names: string[] }) {
  const t = useTranslations("dns")
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("ns_title")}</h2>
        </CardTitle>
        <CardDescription>{t("ns_desc")}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        {names.map((n) => (
          <code key={n} className="bg-muted rounded-md px-2 py-1 font-mono text-sm" data-testid="nameserver">
            {n}
          </code>
        ))}
      </CardContent>
    </Card>
  )
}

function AddZoneDialog({
  account,
  serverIPs,
  onClose,
  onCreated,
}: {
  account: HostingAccount
  serverIPs: string[]
  onClose: () => void
  onCreated: (z: DNSZone) => void
}) {
  const t = useTranslations("dns")
  const tc = useTranslations("common")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof dnsZoneSchema>>({
    resolver: zodResolver(dnsZoneSchema),
    defaultValues: { name: "", defaults: true },
  })
  const create = useMutation({
    mutationFn: (v: z.output<typeof dnsZoneSchema>) =>
      call(api.POST("/api/v1/accounts/{id}/dns/zones", { params: { path: { id: account.id } }, body: v })),
    onSuccess: (d) => {
      toast.success(t("zone_created"))
      onClose()
      onCreated(d.zone)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form noValidate onSubmit={form.handleSubmit((v) => create.mutate(dnsZoneSchema.parse(v)))}>
          <DialogHeader>
            <DialogTitle>{t("add_zone")}</DialogTitle>
            <DialogDescription>{t("add_zone_desc")}</DialogDescription>
          </DialogHeader>
          <div className="my-4 space-y-4">
            <TextField
              control={form.control}
              name="name"
              label={t("zone_label")}
              placeholder="example.com"
              autoComplete="off"
              autoFocus
            />
            <CheckboxField
              control={form.control}
              name="defaults"
              label={t("defaults_label")}
              description={
                serverIPs.length ? t("defaults_help", { ips: serverIPs.join(", ") }) : t("defaults_none")
              }
            />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {tc("cancel")}
            </Button>
            <Button type="submit" disabled={create.isPending}>
              {t("add_zone")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function ZoneDetail({
  zoneId,
  account,
  onBack,
}: {
  zoneId: string
  account: HostingAccount
  onBack: () => void
}) {
  const t = useTranslations("dns")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [editing, setEditing] = useState<DNSRecord | "new" | null>(null)
  const [removing, setRemoving] = useState<DNSRecord | null>(null)
  const [importing, setImporting] = useState(false)
  const zone = useQuery({
    queryKey: keys.dnsZone(zoneId),
    queryFn: () => call(api.GET("/api/v1/dns/zones/{id}", { params: { path: { id: zoneId } } })),
  })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.dnsZone(zoneId) })
    void qc.invalidateQueries({ queryKey: keys.dnsZones(account.id) })
  }
  const remove = useMutation({
    mutationFn: (r: DNSRecord) =>
      call(
        api.DELETE("/api/v1/dns/zones/{id}/records/{record}", {
          params: { path: { id: zoneId, record: r.id } },
        }),
      ),
    onSuccess: () => {
      toast.success(t("record_deleted"))
      setRemoving(null)
      refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const d = zone.data
  const name = d?.zone.name ?? ""

  const columns = useMemo(() => {
    const h = columnHelper<DNSRecord>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        cell: (c) => <code className="font-mono text-sm">{c.getValue()}</code>,
      }),
      h.accessor("type", {
        header: () => t("col_type"),
        cell: (c) => <Badge variant="outline">{c.getValue()}</Badge>,
      }),
      h.accessor("content", {
        header: () => t("col_content"),
        cell: (c) => (
          <code className="line-clamp-2 max-w-md font-mono text-sm break-all">
            {c.row.original.priority !== undefined ? `${c.row.original.priority} ` : ""}
            {c.getValue()}
          </code>
        ),
      }),
      h.accessor("ttl", { header: () => t("col_ttl") }),
      h.display({
        id: "actions",
        cell: (c) => (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                aria-label={t("actions_for", { name: `${c.row.original.name} ${c.row.original.type}` })}
                disabled={ro}
              >
                <MoreHorizontal />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => setEditing(c.row.original)}>{t("edit")}</DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(c.row.original)}>
                {t("delete_record")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ),
      }),
    ])
  }, [t, ro])

  return (
    <div className="space-y-4">
      <Button variant="ghost" size="sm" onClick={onBack}>
        <ArrowLeft /> {t("back")}
      </Button>
      {zone.isError ? (
        <Alert>
          <AlertTitle>{errorMessage(zone.error)}</AlertTitle>
        </Alert>
      ) : !d ? (
        <Skeleton className="h-48 w-full" />
      ) : (
        <>
          <h2 className="text-xl font-semibold" data-testid="zone-name">
            {name}
          </h2>
          <Nameservers names={d.nameservers ?? []} />
          <DNSSECCard
            zoneId={zoneId}
            zoneName={name}
            enabled={d.zone.dnssec}
            keys={d.keys}
            readOnly={ro}
            onChanged={refresh}
          />
          <Card>
            <CardHeader>
              <CardTitle>
                <h2>{t("records_title")}</h2>
              </CardTitle>
              <CardDescription>{t("records_desc")}</CardDescription>
              <CardAction className="flex gap-2">
                <Button
                  variant="outline"
                  onClick={() => setImporting(true)}
                  disabled={ro}
                  data-testid="import-zone"
                >
                  <FileUp /> {t("import")}
                </Button>
                <Button
                  onClick={() => setEditing("new")}
                  disabled={ro || (d.records?.length ?? 0) >= d.limit}
                  data-testid="add-record"
                >
                  <Plus /> {t("add_record")}
                </Button>
              </CardAction>
            </CardHeader>
            <CardContent>
              <DataTable
                label={t("records_title")}
                columns={columns}
                data={d.records ?? []}
                getRowId={(r) => r.id}
                searchPlaceholder={t("search_records")}
                pageSize={50}
                empty={{ title: t("no_records") }}
              />
            </CardContent>
          </Card>
        </>
      )}
      {importing ? (
        <ImportZoneDialog
          zoneId={zoneId}
          zoneName={name}
          onClose={() => setImporting(false)}
          onImported={refresh}
        />
      ) : null}
      {editing ? (
        <RecordSheet
          zoneId={zoneId}
          zoneName={name}
          record={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={refresh}
        />
      ) : null}
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("delete_record_title")}
        description={t("delete_record_desc", {
          record: removing ? `${removing.name} ${removing.type} ${removing.content}` : "",
        })}
        actionLabel={t("delete_record")}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </div>
  )
}

function RecordSheet({
  zoneId,
  zoneName,
  record,
  onClose,
  onSaved,
}: {
  zoneId: string
  zoneName: string
  record?: DNSRecord
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("dns")
  const errorMessage = useErrorMessage()
  const typeId = useId()
  const form = useForm<z.input<typeof dnsRecordSchema>>({
    resolver: zodResolver(dnsRecordSchema),
    defaultValues: {
      name: record?.name ?? "@",
      type: record?.type ?? "A",
      content: record?.content ?? "",
      ttl: String(record?.ttl ?? 3600),
      priority: record?.priority !== undefined ? String(record.priority) : "10",
    },
  })
  const type = useWatch({ control: form.control, name: "type" })
  const hasPrio = type === "MX" || type === "SRV"
  const save = useMutation({
    mutationFn: (v: z.output<typeof dnsRecordSchema>) => {
      const body = {
        ...v,
        ttl: Number(v.ttl),
        priority: v.type === "MX" || v.type === "SRV" ? Number(v.priority) : undefined,
      }
      return record
        ? call(
            api.PUT("/api/v1/dns/zones/{id}/records/{record}", {
              params: { path: { id: zoneId, record: record.id } },
              body,
            }),
          )
        : call(api.POST("/api/v1/dns/zones/{id}/records", { params: { path: { id: zoneId } }, body }))
    },
    onSuccess: () => {
      toast.success(record ? t("record_saved") : t("record_created"))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={record ? t("edit_record") : t("add_record")}
      description={t("record_sheet_desc", { zone: zoneName })}
      submitLabel={record ? t("save") : t("add_record")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(dnsRecordSchema.parse(v)))}
    >
      <Field>
        <FieldLabel htmlFor={typeId}>{t("type_label")}</FieldLabel>
        <Select
          value={type}
          onValueChange={(v) => form.setValue("type", v as (typeof TYPES)[number], { shouldValidate: true })}
        >
          <SelectTrigger id={typeId} className="w-full" data-testid="record-type">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {TYPES.map((x) => (
              <SelectItem key={x} value={x}>
                {x}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      <TextField
        control={form.control}
        name="name"
        label={t("name_label")}
        description={t("name_help", { zone: zoneName })}
        autoComplete="off"
      />
      {hasPrio ? (
        <TextField control={form.control} name="priority" label={t("priority_label")} inputMode="numeric" />
      ) : null}
      <TextField
        control={form.control}
        name="content"
        label={t("content_label")}
        description={t(`content_help_${type}`)}
        autoComplete="off"
        autoFocus={!record}
      />
      <TextField
        control={form.control}
        name="ttl"
        label={t("ttl_label")}
        description={t("ttl_help")}
        inputMode="numeric"
      />
    </SideSheetForm>
  )
}
