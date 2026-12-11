"use client"

import { Button } from "@orbiopanel/ui/components/button"
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@orbiopanel/ui/components/breadcrumb"
import { Card, CardContent } from "@orbiopanel/ui/components/card"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Progress } from "@orbiopanel/ui/components/progress"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@orbiopanel/ui/components/tabs"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  Archive,
  File,
  FilePlus,
  Folder,
  FolderOpen,
  FolderPlus,
  Link2,
  MoreHorizontal,
  Trash2,
  Upload,
} from "lucide-react"
import Link from "next/link"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useLocale, useTranslations } from "next-intl"
import { useMemo, useRef, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { PageHeader } from "@/components/page-header"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { formatBytes } from "@/lib/format"
import { keys, type FileEntry, type HostingAccount, type TrashEntry } from "@/lib/queries"

import { EditorSheet, NameDialog, PermissionsDialog } from "./file-dialogs"
import {
  archiveName,
  cleanDir,
  crumbs,
  extractName,
  formatMode,
  isZip,
  joinPath,
  MAX_EDIT_BYTES,
  modeString,
} from "./paths"
import { downloadUrl, uploadFile } from "./upload"

type View = "files" | "trash"

function useFilesUrl() {
  const params = useSearchParams()
  const router = useRouter()
  const pathname = usePathname()
  const href = (next: { account?: string; path?: string; view?: View }) => {
    const q = new URLSearchParams()
    if (next.account) q.set("account", next.account)
    if (next.path) q.set("path", next.path)
    if (next.view === "trash") q.set("view", "trash")
    const s = q.toString()
    return s ? `${pathname}?${s}` : pathname
  }
  return {
    account: params.get("account") ?? "",
    dir: cleanDir(params.get("path")),
    view: params.get("view") === "trash" ? ("trash" as const) : ("files" as const),
    href,
    go: (next: Parameters<typeof href>[0]) => router.push(href(next)),
  }
}

export function FileManager() {
  const t = useTranslations("files")
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const url = useFilesUrl()
  const accounts = useQuery({ queryKey: keys.accounts, queryFn: () => call(api.GET("/api/v1/accounts")) })
  const usable = useMemo(
    () =>
      (accounts.data?.items ?? []).filter((a) => a.desired_status !== "deleted" && a.status !== "deleting"),
    [accounts.data],
  )
  const account = usable.find((a) => a.id === url.account) ?? usable[0]

  return (
    <>
      <PageHeader title={tn("files")} description={td("files")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Folder />
              </EmptyMedia>
              <EmptyTitle>{t("no_accounts_title")}</EmptyTitle>
              <EmptyDescription>{t("no_accounts_desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : account ? (
        // The tab panels hold the two views, so each tab names a real panel.
        <Tabs value={url.view} onValueChange={(v) => url.go({ account: account.id, view: v as View })}>
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <TabsList>
              <TabsTrigger value="files">
                <FolderOpen /> {t("tab_files")}
              </TabsTrigger>
              <TabsTrigger value="trash">
                <Trash2 /> {t("tab_trash")}
              </TabsTrigger>
            </TabsList>
            {usable.length > 1 ? (
              <Select value={account.id} onValueChange={(id) => url.go({ account: id, view: url.view })}>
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
            ) : null}
          </div>
          {readOnly(account) ? (
            <p className="text-muted-foreground mb-4 text-sm" role="status">
              {t("suspended_read_only")}
            </p>
          ) : null}
          <TabsContent value="files">
            <FilesView key={account.id} account={account} dir={url.dir} href={url.href} go={url.go} />
          </TabsContent>
          <TabsContent value="trash">
            <TrashView key={account.id} account={account} />
          </TabsContent>
        </Tabs>
      ) : null}
    </>
  )
}

function readOnly(a: HostingAccount): boolean {
  return a.status === "suspended" || a.desired_status === "suspended"
}

type Dialog =
  | { kind: "mkdir" | "newfile" }
  | { kind: "rename" | "chmod" | "extract"; entry: FileEntry }
  | { kind: "archive"; names: string[] }
  | { kind: "trash"; names: string[] }
  | { kind: "replace"; files: File[] }

type Uploading = { name: string; sent: number; total: number }

function FilesView({
  account,
  dir,
  href,
  go,
}: {
  account: HostingAccount
  dir: string
  href: ReturnType<typeof useFilesUrl>["href"]
  go: ReturnType<typeof useFilesUrl>["go"]
}) {
  const t = useTranslations("files")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const fileInput = useRef<HTMLInputElement>(null)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [editing, setEditing] = useState<string | null>(null)
  const [uploads, setUploads] = useState<Uploading[]>([])
  const base = { params: { path: { id: account.id } } }

  const list = useQuery({
    queryKey: keys.files(account.id, dir),
    queryFn: () =>
      call(
        api.GET("/api/v1/accounts/{id}/files", {
          params: { path: { id: account.id }, query: { path: dir } },
        }),
      ),
    retry: false,
  })
  const entries = useMemo(() => list.data?.entries ?? [], [list.data])
  const names = useMemo(() => new Set(entries.map((e) => e.name)), [entries])
  const refresh = () => qc.invalidateQueries({ queryKey: keys.filesAll(account.id) })

  const done = (message: string) => () => {
    setDialog(null)
    toast.success(message)
    void refresh()
  }
  const failed = (e: unknown) => toast.error(errorMessage(e))

  const mkdir = useMutation({
    mutationFn: (name: string) =>
      call(api.POST("/api/v1/accounts/{id}/files/folders", { ...base, body: { path: joinPath(dir, name) } })),
    onSuccess: (_, name) => done(t("folder_created", { name }))(),
    onError: failed,
  })
  const newFile = useMutation({
    mutationFn: (name: string) =>
      call(
        api.PUT("/api/v1/accounts/{id}/files/content", {
          ...base,
          body: { path: joinPath(dir, name), content: "", create: true },
        }),
      ),
    onSuccess: (_, name) => {
      done(t("file_created", { name }))()
      setEditing(joinPath(dir, name))
    },
    onError: failed,
  })
  const rename = useMutation({
    mutationFn: ({ from, to }: { from: string; to: string }) =>
      call(
        api.POST("/api/v1/accounts/{id}/files/move", {
          ...base,
          body: { from: joinPath(dir, from), to: joinPath(dir, to) },
        }),
      ),
    onSuccess: (_, v) => done(t("renamed", { name: v.to }))(),
    onError: failed,
  })
  const chmod = useMutation({
    mutationFn: ({ name, mode }: { name: string; mode: number }) =>
      call(
        api.POST("/api/v1/accounts/{id}/files/permissions", {
          ...base,
          body: { path: joinPath(dir, name), mode },
        }),
      ),
    onSuccess: (_, v) => done(t("chmod_done", { name: v.name, mode: formatMode(v.mode) }))(),
    onError: failed,
  })
  const trash = useMutation({
    mutationFn: (list: string[]) =>
      call(
        api.POST("/api/v1/accounts/{id}/files/trash", {
          ...base,
          body: { paths: list.map((n) => joinPath(dir, n)) },
        }),
      ),
    onSuccess: (_, list) => done(t("trashed", { count: list.length }))(),
    onError: failed,
  })
  const archive = useMutation({
    mutationFn: ({ list, dest }: { list: string[]; dest: string }) =>
      call(
        api.POST("/api/v1/accounts/{id}/files/archive", {
          ...base,
          body: { paths: list.map((n) => joinPath(dir, n)), dest: joinPath(dir, dest) },
        }),
      ),
    onSuccess: (res, v) => {
      done(t("archived", { name: v.dest, count: res.files }))()
      if (res.skipped > 0) toast.info(t("archive_skipped", { count: res.skipped }))
    },
    onError: failed,
  })
  const extract = useMutation({
    mutationFn: ({ name, dest }: { name: string; dest: string }) =>
      call(
        api.POST("/api/v1/accounts/{id}/files/extract", {
          ...base,
          body: { path: joinPath(dir, name), dest: joinPath(dir, dest) },
        }),
      ),
    onSuccess: (res, v) => {
      done(t("extracted", { name: v.dest, count: res.files }))()
      if (res.skipped > 0) toast.info(t("archive_skipped", { count: res.skipped }))
    },
    onError: failed,
  })

  const startUploads = async (files: File[], overwrite: boolean) => {
    setDialog(null)
    for (const file of files) {
      setUploads((u) => [...u, { name: file.name, sent: 0, total: file.size }])
      try {
        await uploadFile({
          accountId: account.id,
          path: joinPath(dir, file.name),
          file,
          overwrite,
          onProgress: (p) =>
            setUploads((u) =>
              u.map((x) => (x.name === file.name ? { ...x, sent: p.sent, total: p.total } : x)),
            ),
        })
        toast.success(t("uploaded", { name: file.name }))
      } catch (e) {
        toast.error(t("upload_failed", { name: file.name, reason: errorMessage(e) }))
      } finally {
        setUploads((u) => u.filter((x) => x.name !== file.name))
        void refresh()
      }
    }
  }
  const pickFiles = (list: FileList | null) => {
    const files = [...(list ?? [])]
    if (fileInput.current) fileInput.current.value = ""
    if (!files.length) return
    if (files.some((f) => names.has(f.name))) setDialog({ kind: "replace", files })
    else void startUploads(files, false)
  }

  const columns = useMemo(() => {
    const h = columnHelper<FileEntry>()
    const icon = (e: FileEntry) =>
      e.kind === "dir" ? (
        <Folder className="text-muted-foreground size-4 shrink-0" aria-hidden />
      ) : e.kind === "symlink" ? (
        <Link2 className="text-muted-foreground size-4 shrink-0" aria-hidden />
      ) : (
        <File className="text-muted-foreground size-4 shrink-0" aria-hidden />
      )
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        sortFn: "text",
        cell: (c) => {
          const e = c.row.original
          const label = (
            <span className="flex items-center gap-2">
              {icon(e)}
              <span className="font-medium break-all">{e.name}</span>
            </span>
          )
          if (e.kind === "dir") {
            return (
              <Link
                href={href({ account: account.id, path: joinPath(dir, e.name) })}
                className="hover:underline"
              >
                {label}
              </Link>
            )
          }
          if (e.kind === "file" && e.size <= MAX_EDIT_BYTES) {
            return (
              <button
                type="button"
                className="text-left hover:underline"
                onClick={() => setEditing(joinPath(dir, e.name))}
              >
                {label}
              </button>
            )
          }
          return (
            <span title={e.link_target ? t("link_to", { target: e.link_target }) : undefined}>{label}</span>
          )
        },
      }),
      h.accessor("size", {
        header: () => t("col_size"),
        cell: (c) =>
          c.row.original.kind === "file" ? (
            <span className="tabular-nums">{formatBytes(c.getValue(), locale)}</span>
          ) : (
            <span className="text-muted-foreground">—</span>
          ),
      }),
      h.accessor("mode", {
        header: () => t("col_permissions"),
        enableSorting: false,
        cell: (c) => (
          <span className="font-mono text-xs" title={modeString(c.getValue())}>
            {formatMode(c.getValue())}
          </span>
        ),
      }),
      h.accessor("modified_at", {
        header: () => t("col_modified"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
      h.display({
        id: "actions",
        header: () => <span className="sr-only">{t("col_actions")}</span>,
        cell: (c) => {
          const e = c.row.original
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" aria-label={t("actions_for", { name: e.name })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {e.kind === "dir" ? (
                  <DropdownMenuItem onSelect={() => go({ account: account.id, path: joinPath(dir, e.name) })}>
                    {t("open")}
                  </DropdownMenuItem>
                ) : null}
                {e.kind === "file" && e.size <= MAX_EDIT_BYTES ? (
                  <DropdownMenuItem onSelect={() => setEditing(joinPath(dir, e.name))}>
                    {ro ? t("view") : t("edit")}
                  </DropdownMenuItem>
                ) : null}
                {e.kind === "file" ? (
                  <DropdownMenuItem asChild>
                    <a href={downloadUrl(account.id, joinPath(dir, e.name))} download>
                      {t("download")}
                    </a>
                  </DropdownMenuItem>
                ) : null}
                {!ro ? (
                  <>
                    {e.kind === "file" && isZip(e.name) ? (
                      <DropdownMenuItem onSelect={() => setDialog({ kind: "extract", entry: e })}>
                        {t("extract")}
                      </DropdownMenuItem>
                    ) : null}
                    <DropdownMenuItem onSelect={() => setDialog({ kind: "archive", names: [e.name] })}>
                      {t("compress")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setDialog({ kind: "rename", entry: e })}>
                      {t("rename")}
                    </DropdownMenuItem>
                    {e.kind !== "symlink" ? (
                      <DropdownMenuItem onSelect={() => setDialog({ kind: "chmod", entry: e })}>
                        {t("permissions")}
                      </DropdownMenuItem>
                    ) : null}
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      onSelect={() => setDialog({ kind: "trash", names: [e.name] })}
                    >
                      {t("move_to_trash")}
                    </DropdownMenuItem>
                  </>
                ) : null}
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, locale, href, go, account.id, dir, ro])

  return (
    <>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <Breadcrumb>
          <BreadcrumbList>
            <BreadcrumbItem>
              {dir ? (
                <BreadcrumbLink asChild>
                  <Link href={href({ account: account.id })}>{t("home")}</Link>
                </BreadcrumbLink>
              ) : (
                <BreadcrumbPage>{t("home")}</BreadcrumbPage>
              )}
            </BreadcrumbItem>
            {crumbs(dir).map((c, i, all) => (
              <span key={c.path} className="contents">
                <BreadcrumbSeparator />
                <BreadcrumbItem>
                  {i === all.length - 1 ? (
                    <BreadcrumbPage>{c.name}</BreadcrumbPage>
                  ) : (
                    <BreadcrumbLink asChild>
                      <Link href={href({ account: account.id, path: c.path })}>{c.name}</Link>
                    </BreadcrumbLink>
                  )}
                </BreadcrumbItem>
              </span>
            ))}
          </BreadcrumbList>
        </Breadcrumb>
        {!ro ? (
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" onClick={() => setDialog({ kind: "mkdir" })} data-testid="new-folder">
              <FolderPlus /> {t("new_folder")}
            </Button>
            <Button variant="outline" onClick={() => setDialog({ kind: "newfile" })} data-testid="new-file">
              <FilePlus /> {t("new_file")}
            </Button>
            <Button onClick={() => fileInput.current?.click()} disabled={uploads.length > 0}>
              <Upload /> {t("upload")}
            </Button>
            <input
              ref={fileInput}
              type="file"
              multiple
              className="sr-only"
              tabIndex={-1}
              aria-hidden
              data-testid="upload-input"
              onChange={(e) => pickFiles(e.target.files)}
            />
          </div>
        ) : null}
      </div>
      {uploads.length > 0 ? (
        <Card className="mb-4">
          <CardContent className="space-y-3">
            {uploads.map((u) => (
              <div key={u.name} className="space-y-1">
                <div className="flex justify-between gap-2 text-sm">
                  <span className="truncate">{t("uploading", { name: u.name })}</span>
                  <span className="text-muted-foreground tabular-nums">
                    {formatBytes(u.sent, locale)} / {formatBytes(u.total, locale)}
                  </span>
                </div>
                <Progress value={u.total ? (u.sent / u.total) * 100 : 100} aria-label={u.name} />
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}
      <Card>
        <CardContent>
          {list.isError ? (
            <p className="py-8 text-center text-sm" role="alert">
              {errorMessage(list.error)}
            </p>
          ) : (
            <DataTable
              label={t("table_label", { folder: dir || t("home") })}
              columns={columns}
              data={list.data ? entries : undefined}
              isLoading={list.isPending}
              getRowId={(r) => r.name}
              pageSize={50}
              searchPlaceholder={t("search")}
              empty={{ title: t("empty"), description: ro ? undefined : t("empty_hint"), icon: <Folder /> }}
              bulkActions={
                ro
                  ? undefined
                  : (ids, clear) => (
                      <>
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            setDialog({ kind: "archive", names: ids })
                            clear()
                          }}
                        >
                          <Archive /> {t("compress")}
                        </Button>
                        <Button
                          size="sm"
                          variant="destructive"
                          onClick={() => {
                            setDialog({ kind: "trash", names: ids })
                            clear()
                          }}
                        >
                          <Trash2 /> {t("move_to_trash")}
                        </Button>
                      </>
                    )
              }
            />
          )}
          {list.data?.truncated ? (
            <p className="text-muted-foreground mt-3 text-sm">{t("truncated")}</p>
          ) : null}
          {list.data && list.data.hidden > 0 ? (
            <p className="text-muted-foreground mt-3 text-sm">
              {t("hidden_names", { count: list.data.hidden })}
            </p>
          ) : null}
        </CardContent>
      </Card>

      {dialog?.kind === "mkdir" ? (
        <NameDialog
          title={t("new_folder")}
          label={t("name_label")}
          submitLabel={t("create")}
          pending={mkdir.isPending}
          onSubmit={(n) => mkdir.mutate(n)}
          onClose={() => setDialog(null)}
        />
      ) : null}
      {dialog?.kind === "newfile" ? (
        <NameDialog
          title={t("new_file")}
          label={t("name_label")}
          submitLabel={t("create")}
          pending={newFile.isPending}
          onSubmit={(n) => newFile.mutate(n)}
          onClose={() => setDialog(null)}
        />
      ) : null}
      {dialog?.kind === "rename" ? (
        <NameDialog
          title={t("rename_title", { name: dialog.entry.name })}
          label={t("name_label")}
          initial={dialog.entry.name}
          submitLabel={t("rename")}
          pending={rename.isPending}
          onSubmit={(n) => rename.mutate({ from: dialog.entry.name, to: n })}
          onClose={() => setDialog(null)}
        />
      ) : null}
      {dialog?.kind === "chmod" ? (
        <PermissionsDialog
          name={dialog.entry.name}
          mode={dialog.entry.mode}
          pending={chmod.isPending}
          onSubmit={(mode) => chmod.mutate({ name: dialog.entry.name, mode })}
          onClose={() => setDialog(null)}
        />
      ) : null}
      {dialog?.kind === "archive" ? (
        <NameDialog
          title={t("compress_title", { count: dialog.names.length })}
          label={t("archive_name_label")}
          initial={archiveName(dialog.names, names)}
          submitLabel={t("compress")}
          pending={archive.isPending}
          onSubmit={(n) => archive.mutate({ list: dialog.names, dest: n })}
          onClose={() => setDialog(null)}
        />
      ) : null}
      {dialog?.kind === "extract" ? (
        <NameDialog
          title={t("extract_title", { name: dialog.entry.name })}
          description={t("extract_desc")}
          label={t("extract_folder_label")}
          initial={extractName(dialog.entry.name, names)}
          submitLabel={t("extract")}
          pending={extract.isPending}
          onSubmit={(n) => extract.mutate({ name: dialog.entry.name, dest: n })}
          onClose={() => setDialog(null)}
        />
      ) : null}
      <ConfirmDestructive
        open={dialog?.kind === "trash"}
        onOpenChange={(o) => !o && setDialog(null)}
        title={t("trash_title", { count: dialog?.kind === "trash" ? dialog.names.length : 0 })}
        description={
          dialog?.kind === "trash" && dialog.names.length === 1
            ? t("trash_desc_one", { name: dialog.names[0] ?? "" })
            : t("trash_desc_many")
        }
        actionLabel={t("move_to_trash")}
        pending={trash.isPending}
        onConfirm={() => dialog?.kind === "trash" && trash.mutate(dialog.names)}
      />
      <ConfirmDestructive
        open={dialog?.kind === "replace"}
        onOpenChange={(o) => !o && setDialog(null)}
        title={t("replace_title")}
        description={t("replace_desc", {
          names:
            dialog?.kind === "replace"
              ? dialog.files
                  .filter((f) => names.has(f.name))
                  .map((f) => f.name)
                  .join(", ")
              : "",
        })}
        actionLabel={t("replace")}
        onConfirm={() => dialog?.kind === "replace" && void startUploads(dialog.files, true)}
      />
      {editing ? (
        <EditorSheet accountId={account.id} path={editing} readOnly={ro} onClose={() => setEditing(null)} />
      ) : null}
    </>
  )
}

function TrashView({ account }: { account: HostingAccount }) {
  const t = useTranslations("files")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const ro = readOnly(account)
  const [deleting, setDeleting] = useState<TrashEntry | "all" | null>(null)
  const base = { params: { path: { id: account.id } } }

  const list = useQuery({
    queryKey: keys.trash(account.id),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/files/trash", base)),
    retry: false,
  })
  const refresh = () => qc.invalidateQueries({ queryKey: keys.filesAll(account.id) })

  const restore = useMutation({
    mutationFn: (e: TrashEntry) =>
      call(
        api.POST("/api/v1/accounts/{id}/files/trash/{trash_id}/restore", {
          params: { path: { id: account.id, trash_id: e.id } },
          body: {},
        }),
      ),
    onSuccess: (res) => {
      toast.success(t("restored", { path: res.path }))
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const remove = useMutation({
    mutationFn: (target: TrashEntry | "all") =>
      call(
        api.POST("/api/v1/accounts/{id}/files/trash/delete", {
          ...base,
          body: target === "all" ? { all: true } : { ids: [target.id] },
        }),
      ),
    onSuccess: (res) => {
      setDeleting(null)
      toast.success(t("trash_deleted", { count: res.deleted }))
      void refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const columns = useMemo(() => {
    const h = columnHelper<TrashEntry>()
    return h.columns([
      h.accessor("original_path", {
        header: () => t("col_original"),
        sortFn: "text",
        cell: (c) => (
          <span className="flex items-center gap-2">
            {c.row.original.kind === "dir" ? (
              <Folder className="text-muted-foreground size-4 shrink-0" aria-hidden />
            ) : (
              <File className="text-muted-foreground size-4 shrink-0" aria-hidden />
            )}
            <span className="font-mono text-xs break-all">{c.getValue()}</span>
          </span>
        ),
      }),
      h.accessor("size", {
        header: () => t("col_size"),
        cell: (c) =>
          c.row.original.kind === "file" ? (
            <span className="tabular-nums">{formatBytes(c.getValue(), locale)}</span>
          ) : (
            <span className="text-muted-foreground">—</span>
          ),
      }),
      h.accessor("deleted_at", {
        header: () => t("col_deleted"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
      h.display({
        id: "actions",
        header: () => <span className="sr-only">{t("col_actions")}</span>,
        cell: (c) =>
          ro ? null : (
            <span className="flex justify-end gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={restore.isPending}
                onClick={() => restore.mutate(c.row.original)}
                aria-label={t("restore_named", { path: c.row.original.original_path })}
              >
                {t("restore")}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => setDeleting(c.row.original)}
                aria-label={t("delete_forever_named", { path: c.row.original.original_path })}
              >
                <Trash2 />
              </Button>
            </span>
          ),
      }),
    ])
  }, [t, locale, ro, restore])

  const items = list.data?.items ?? []
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <p className="text-muted-foreground text-sm">{t("trash_hint")}</p>
        {!ro ? (
          <Button variant="outline" disabled={items.length === 0} onClick={() => setDeleting("all")}>
            <Trash2 /> {t("empty_trash")}
          </Button>
        ) : null}
      </div>
      <Card>
        <CardContent>
          {list.isError ? (
            <p className="py-8 text-center text-sm" role="alert">
              {errorMessage(list.error)}
            </p>
          ) : (
            <DataTable
              label={t("tab_trash")}
              columns={columns}
              data={list.data ? items : undefined}
              isLoading={list.isPending}
              getRowId={(r) => r.id}
              pageSize={50}
              empty={{ title: t("trash_empty"), icon: <Trash2 /> }}
            />
          )}
        </CardContent>
      </Card>
      <ConfirmDestructive
        open={deleting !== null}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={deleting === "all" ? t("empty_trash_title") : t("delete_forever_title")}
        description={
          deleting === "all"
            ? t("empty_trash_desc", { count: items.length })
            : t("delete_forever_desc", { path: deleting?.original_path ?? "" })
        }
        actionLabel={deleting === "all" ? t("empty_trash") : t("delete_forever")}
        pending={remove.isPending}
        onConfirm={() => deleting && remove.mutate(deleting)}
      />
    </>
  )
}
