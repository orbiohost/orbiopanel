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
import { Label } from "@orbiopanel/ui/components/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Copy, Database, FolderOpen, MoreHorizontal, Plus, UserPlus } from "lucide-react"
import Link from "next/link"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useLocale, useTranslations } from "next-intl"
import { useId, useMemo, useState } from "react"
import { useForm, useWatch } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { JobProgress } from "@/components/job-progress/job-progress"
import { TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { formatBytes } from "@/lib/format"
import { keys, type CustomerDatabase, type DbUser, type HostingAccount } from "@/lib/queries"
import { dbNameSchema, dumpPathSchema } from "@/lib/schemas"

type Access = "all" | "read_only"
const NONE = "none"

function readOnly(a: HostingAccount): boolean {
  return a.status === "suspended" || a.desired_status === "suspended"
}

export function DatabasesView() {
  const t = useTranslations("databases")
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
      <PageHeader title={tn("databases")} description={td("databases")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Database />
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
          <AccountDatabases key={account.id} account={account} />
        </>
      ) : null}
    </>
  )
}

type Dialog =
  | { kind: "newdb" | "newuser" }
  | { kind: "access" | "import"; db: CustomerDatabase }
  | { kind: "dropdb"; db: CustomerDatabase }
  | { kind: "dropuser" | "reset"; user: DbUser }

function AccountDatabases({ account }: { account: HostingAccount }) {
  const t = useTranslations("databases")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [secret, setSecret] = useState<{ user: string; password: string } | null>(null)
  const [running, setRunning] = useState<DbRun | null>(null)
  const close = () => setDialog(null)
  const refresh = () => qc.invalidateQueries({ queryKey: keys.databasesAll(account.id) })

  const dbs = useQuery({
    queryKey: keys.databases(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/databases", { params: { path: { id: account.id } } })),
  })
  const users = useQuery({
    queryKey: keys.dbUsers(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/db-users", { params: { path: { id: account.id } } })),
  })
  const dbItems = dbs.data?.items ?? []
  const userItems = users.data?.items ?? []
  const atLimit = dbs.isSuccess && dbItems.length >= dbs.data.limit

  const dropDb = useMutation({
    mutationFn: (db: CustomerDatabase) =>
      call(api.DELETE("/api/v1/databases/{id}", { params: { path: { id: db.id } } })),
    onSuccess: (_, db) => {
      toast.success(t("db_dropped", { name: db.name }))
      close()
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const exportDb = useMutation({
    mutationFn: (db: CustomerDatabase) =>
      call(api.POST("/api/v1/databases/{id}/export", { params: { path: { id: db.id } } })),
    onSuccess: (res, db) => setRunning({ db, jobId: res.job.id, path: res.path, export: true }),
    onError: (e) => toast.error(errorMessage(e)),
  })
  // mutate is stable across renders, so the column definitions can use it.
  const startExport = exportDb.mutate
  const dropUser = useMutation({
    mutationFn: (u: DbUser) => call(api.DELETE("/api/v1/db-users/{id}", { params: { path: { id: u.id } } })),
    onSuccess: (_, u) => {
      toast.success(t("user_dropped", { name: u.name }))
      close()
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const reset = useMutation({
    mutationFn: (u: DbUser) =>
      call(api.POST("/api/v1/db-users/{id}/password", { params: { path: { id: u.id } } })),
    onSuccess: (res) => {
      close()
      setSecret({ user: res.user.name, password: res.password })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const dbColumns = useMemo(() => {
    const h = columnHelper<CustomerDatabase>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_database"),
        cell: (c) => <span className="font-mono text-sm">{c.getValue()}</span>,
      }),
      h.accessor("size_bytes", {
        header: () => t("col_size"),
        cell: (c) => formatBytes(c.getValue(), locale),
      }),
      h.accessor((r) => (r.grants ?? []).map((g) => g.user_name).join(" "), {
        id: "users",
        header: () => t("col_users"),
        enableSorting: false,
        cell: (c) => <GrantList items={(c.row.original.grants ?? []).map((g) => [g.user_name, g.access])} />,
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
          const db = c.row.original
          return ro ? null : (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label={t("actions_for", { name: db.name })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setDialog({ kind: "access", db })}>
                  {t("manage_access")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => startExport(db)}>{t("export")}</DropdownMenuItem>
                <DropdownMenuItem onSelect={() => setDialog({ kind: "import", db })}>
                  {t("import")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onSelect={() => setDialog({ kind: "dropdb", db })}>
                  {t("drop_db")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, locale, ro, startExport])

  const userColumns = useMemo(() => {
    const h = columnHelper<DbUser>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_user"),
        cell: (c) => <span className="font-mono text-sm">{c.getValue()}</span>,
      }),
      h.accessor((r) => (r.grants ?? []).map((g) => g.database_name).join(" "), {
        id: "databases",
        header: () => t("col_databases"),
        enableSorting: false,
        cell: (c) => (
          <GrantList items={(c.row.original.grants ?? []).map((g) => [g.database_name, g.access])} />
        ),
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
          const user = c.row.original
          return ro ? null : (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label={t("actions_for", { name: user.name })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setDialog({ kind: "reset", user })}>
                  {t("reset_password")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => setDialog({ kind: "dropuser", user })}
                >
                  {t("drop_user")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, ro])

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
            <h2>{t("databases_title")}</h2>
          </CardTitle>
          <CardDescription>
            {dbs.isSuccess
              ? t("databases_count", { count: dbItems.length, limit: dbs.data.limit })
              : t("databases_desc")}
          </CardDescription>
          {!ro ? (
            <CardAction>
              <Button
                onClick={() => setDialog({ kind: "newdb" })}
                disabled={!dbs.isSuccess || atLimit}
                data-testid="new-database"
              >
                <Plus /> {t("new_database")}
              </Button>
            </CardAction>
          ) : null}
        </CardHeader>
        <CardContent>
          {dbs.isError ? (
            <Alert variant="destructive" className="mb-4">
              <AlertDescription>{errorMessage(dbs.error)}</AlertDescription>
            </Alert>
          ) : null}
          <DataTable
            label={t("databases_title")}
            columns={dbColumns}
            data={dbs.isError ? [] : (dbs.data?.items ?? undefined)}
            isLoading={dbs.isPending}
            getRowId={(r) => r.id}
            empty={{ title: t("databases_empty"), description: t("databases_empty_hint") }}
          />
          <p className="text-muted-foreground mt-3 text-xs">{t("connect_hint")}</p>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("users_title")}</h2>
          </CardTitle>
          <CardDescription>{t("users_desc")}</CardDescription>
          {!ro ? (
            <CardAction>
              <Button
                variant="outline"
                onClick={() => setDialog({ kind: "newuser" })}
                disabled={!users.isSuccess}
                data-testid="new-db-user"
              >
                <UserPlus /> {t("new_user")}
              </Button>
            </CardAction>
          ) : null}
        </CardHeader>
        <CardContent>
          <DataTable
            label={t("users_title")}
            columns={userColumns}
            data={users.isError ? [] : (users.data?.items ?? undefined)}
            isLoading={users.isPending}
            getRowId={(r) => r.id}
            empty={{ title: t("users_empty"), description: t("users_empty_hint") }}
          />
        </CardContent>
      </Card>

      {dialog?.kind === "newdb" ? (
        <NameSheet
          account={account}
          kind="database"
          onClose={close}
          onCreated={(name) => {
            toast.success(t("db_created", { name }))
            void refresh()
          }}
        />
      ) : null}
      {dialog?.kind === "newuser" ? (
        <NameSheet
          account={account}
          kind="user"
          onClose={close}
          onCreated={(name, password) => {
            void refresh()
            if (password) setSecret({ user: name, password })
          }}
        />
      ) : null}
      {dialog?.kind === "import" ? (
        <ImportSheet
          db={dialog.db}
          onClose={close}
          onStarted={(jobId, path) => setRunning({ db: dialog.db, jobId, path, export: false })}
        />
      ) : null}
      {running ? (
        <DbJobDialog
          account={account}
          run={running}
          onFinished={() => void refresh()}
          onClose={() => setRunning(null)}
        />
      ) : null}
      {dialog?.kind === "access" ? (
        <AccessSheet db={dialog.db} users={userItems} onClose={close} onSaved={() => void refresh()} />
      ) : null}
      <ConfirmDestructive
        open={dialog?.kind === "dropdb"}
        onOpenChange={(o) => !o && close()}
        title={t("drop_db_title")}
        description={t("drop_db_desc", { name: dialog?.kind === "dropdb" ? dialog.db.name : "" })}
        confirmText={dialog?.kind === "dropdb" ? dialog.db.name : undefined}
        actionLabel={t("drop_db")}
        pending={dropDb.isPending}
        onConfirm={() => dialog?.kind === "dropdb" && dropDb.mutate(dialog.db)}
      />
      <ConfirmDestructive
        open={dialog?.kind === "dropuser"}
        onOpenChange={(o) => !o && close()}
        title={t("drop_user_title")}
        description={t("drop_user_desc", { name: dialog?.kind === "dropuser" ? dialog.user.name : "" })}
        actionLabel={t("drop_user")}
        pending={dropUser.isPending}
        onConfirm={() => dialog?.kind === "dropuser" && dropUser.mutate(dialog.user)}
      />
      <ConfirmDestructive
        open={dialog?.kind === "reset"}
        onOpenChange={(o) => !o && close()}
        title={t("reset_title")}
        description={t("reset_desc", { name: dialog?.kind === "reset" ? dialog.user.name : "" })}
        actionLabel={t("reset_password")}
        pending={reset.isPending}
        onConfirm={() => dialog?.kind === "reset" && reset.mutate(dialog.user)}
      />
      <PasswordDialog secret={secret} onClose={() => setSecret(null)} />
    </div>
  )
}

function GrantList({ items }: { items: [string, string][] }) {
  const t = useTranslations("databases")
  if (items.length === 0) return <span className="text-muted-foreground text-sm">{t("no_access")}</span>
  return (
    <ul className="flex flex-wrap gap-1.5">
      {items.map(([name, access]) => (
        <li key={name}>
          <Badge variant={access === "all" ? "secondary" : "outline"} className="font-mono">
            {name} · {access === "all" ? t("access_all") : t("access_read_only")}
          </Badge>
        </li>
      ))}
    </ul>
  )
}

function NameSheet({
  account,
  kind,
  onClose,
  onCreated,
}: {
  account: HostingAccount
  kind: "database" | "user"
  onClose: () => void
  onCreated: (fullName: string, password?: string) => void
}) {
  const t = useTranslations("databases")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof dbNameSchema>>({
    resolver: zodResolver(dbNameSchema),
    defaultValues: { name: "" },
  })
  const name = useWatch({ control: form.control, name: "name" })
  const create = useMutation({
    mutationFn: async (v: z.output<typeof dbNameSchema>) => {
      const opts = { params: { path: { id: account.id } }, body: { name: v.name } }
      if (kind === "database") {
        const db = await call(api.POST("/api/v1/accounts/{id}/databases", opts))
        return { name: db.name, password: undefined }
      }
      const res = await call(api.POST("/api/v1/accounts/{id}/db-users", opts))
      return { name: res.user.name, password: res.password }
    },
    onSuccess: (res) => {
      onClose()
      onCreated(res.name, res.password)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const prefix = `${account.name}_`
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={kind === "database" ? t("new_database") : t("new_user")}
      description={kind === "database" ? t("new_database_desc") : t("new_user_desc")}
      submitLabel={t("create")}
      pending={create.isPending}
      onSubmit={form.handleSubmit((v) => create.mutate(dbNameSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="name"
        label={t("name_label")}
        description={t("name_help", { name: prefix + (name.trim() || "…") })}
        placeholder={kind === "database" ? "wp" : "app"}
        autoComplete="off"
        autoFocus
      />
    </SideSheetForm>
  )
}

function AccessSheet({
  db,
  users,
  onClose,
  onSaved,
}: {
  db: CustomerDatabase
  users: DbUser[]
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("databases")
  const errorMessage = useErrorMessage()
  const baseId = useId()
  const [access, setAccess] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      users.map((u) => [u.id, (db.grants ?? []).find((g) => g.user_id === u.id)?.access ?? NONE]),
    ),
  )
  const save = useMutation({
    mutationFn: () =>
      call(
        api.PUT("/api/v1/databases/{id}/grants", {
          params: { path: { id: db.id } },
          body: {
            grants: Object.entries(access)
              .filter(([, a]) => a !== NONE)
              .map(([user_id, a]) => ({ user_id, access: a as Access })),
          },
        }),
      ),
    onSuccess: () => {
      toast.success(t("access_saved", { name: db.name }))
      onClose()
      onSaved()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("access_title", { name: db.name })}
      description={t("access_desc")}
      submitLabel={t("save")}
      pending={save.isPending}
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate()
      }}
    >
      {users.length === 0 ? (
        <p className="text-muted-foreground text-sm">{t("access_no_users")}</p>
      ) : (
        <div className="flex flex-col gap-4">
          {users.map((u, i) => (
            <div key={u.id} className="flex flex-col gap-2">
              <Label htmlFor={`${baseId}-${i}`} className="font-mono">
                {u.name}
              </Label>
              <Select
                value={access[u.id] ?? NONE}
                onValueChange={(v) => setAccess((a) => ({ ...a, [u.id]: v }))}
              >
                <SelectTrigger id={`${baseId}-${i}`} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={NONE}>{t("access_none")}</SelectItem>
                  <SelectItem value="read_only">{t("access_read_only")}</SelectItem>
                  <SelectItem value="all">{t("access_all")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
          ))}
        </div>
      )}
    </SideSheetForm>
  )
}

type DbRun = { db: CustomerDatabase; jobId: string; path: string; export: boolean }

function ImportSheet({
  db,
  onClose,
  onStarted,
}: {
  db: CustomerDatabase
  onClose: () => void
  onStarted: (jobId: string, path: string) => void
}) {
  const t = useTranslations("databases")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof dumpPathSchema>>({
    resolver: zodResolver(dumpPathSchema),
    defaultValues: { path: "" },
  })
  const start = useMutation({
    mutationFn: (v: z.output<typeof dumpPathSchema>) =>
      call(
        api.POST("/api/v1/databases/{id}/import", {
          params: { path: { id: db.id } },
          body: { path: v.path },
        }),
      ),
    onSuccess: (res) => {
      onClose()
      onStarted(res.job.id, res.path)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("import_title", { name: db.name })}
      description={t("import_desc")}
      submitLabel={t("import_submit")}
      pending={start.isPending}
      onSubmit={form.handleSubmit((v) => start.mutate(dumpPathSchema.parse(v)))}
    >
      <TextField
        control={form.control}
        name="path"
        label={t("import_path_label")}
        description={t("import_path_help")}
        placeholder="backups/site.sql.gz"
        autoComplete="off"
        autoFocus
      />
    </SideSheetForm>
  )
}

/** Follows an export or import job; an export ends with a link to its file. */
function DbJobDialog({
  account,
  run,
  onFinished,
  onClose,
}: {
  account: HostingAccount
  run: DbRun
  onFinished: () => void
  onClose: () => void
}) {
  const t = useTranslations("databases")
  const [status, setStatus] = useState<string | null>(null)
  const folder = run.path.includes("/") ? run.path.slice(0, run.path.lastIndexOf("/")) : ""
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {run.export
              ? t("export_title", { name: run.db.name })
              : t("import_running_title", { name: run.db.name })}
          </DialogTitle>
          <DialogDescription className="font-mono break-all">{run.path}</DialogDescription>
        </DialogHeader>
        <JobProgress
          jobId={run.jobId}
          onDone={(s) => {
            setStatus(s)
            onFinished()
          }}
        />
        <DialogFooter>
          {run.export && status === "succeeded" ? (
            <Button asChild variant="outline">
              <Link href={`/files?account=${account.id}&path=${encodeURIComponent(folder)}`}>
                <FolderOpen /> {t("open_in_files")}
              </Link>
            </Button>
          ) : null}
          <Button onClick={onClose}>{t("close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** Shows a new password once. The panel does not keep it. */
function PasswordDialog({
  secret,
  onClose,
}: {
  secret: { user: string; password: string } | null
  onClose: () => void
}) {
  const t = useTranslations("databases")
  return (
    <Dialog open={secret !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("password_title")}</DialogTitle>
          <DialogDescription>{t("password_desc")}</DialogDescription>
        </DialogHeader>
        <dl className="bg-muted/60 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 rounded-lg border p-4 text-sm">
          <dt className="text-muted-foreground">{t("password_user")}</dt>
          <dd className="font-mono break-all">{secret?.user}</dd>
          <dt className="text-muted-foreground">{t("password_label")}</dt>
          <dd className="font-mono break-all" data-testid="db-password">
            {secret?.password}
          </dd>
        </dl>
        <DialogFooter className="sm:justify-between">
          <Button
            variant="outline"
            onClick={() => {
              if (secret)
                void navigator.clipboard.writeText(secret.password).then(() => toast.success(t("copied")))
            }}
          >
            <Copy /> {t("copy")}
          </Button>
          <Button onClick={onClose}>{t("password_done")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
