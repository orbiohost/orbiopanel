"use client"

import { zodResolver } from "@hookform/resolvers/zod"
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
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Cloud, KeyRound, MoreHorizontal, Pencil, Plus, Trash2 } from "lucide-react"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { TextField } from "@/components/form-field"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { createCredential, useWebAuthnSupported } from "@/lib/passkey"
import { keys, type PasskeyItem } from "@/lib/queries"
import { labelSchema } from "@/lib/schemas"

type Mode = { kind: "add" } | { kind: "rename"; item: PasskeyItem }

function PasskeySheet({ mode, onClose }: { mode: Mode | null; onClose: () => void }) {
  const t = useTranslations("security.passkeys")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const withReauth = useReauth()
  const form = useForm<z.input<typeof labelSchema>>({
    resolver: zodResolver(labelSchema),
    values: { name: mode?.kind === "rename" ? mode.item.name : "" },
  })
  const done = (msg: string) => {
    toast.success(msg)
    void qc.invalidateQueries({ queryKey: keys.passkeys })
    void qc.invalidateQueries({ queryKey: keys.me })
    onClose()
  }
  const onError = (e: unknown) => {
    if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
  }
  const add = useMutation({
    mutationFn: (name: string) =>
      withReauth(async () => {
        const opts = await call(api.POST("/api/v1/me/passkeys/register/options"))
        const credential = await createCredential(opts)
        return call(api.POST("/api/v1/me/passkeys/register/verify", { body: { name, credential } }))
      }),
    onSuccess: () => done(t("added")),
    onError,
  })
  const rename = useMutation({
    mutationFn: ({ id, name }: { id: string; name: string }) =>
      call(api.PATCH("/api/v1/me/passkeys/{id}", { params: { path: { id } }, body: { name } })),
    onSuccess: () => done(t("renamed")),
    onError,
  })
  const pending = add.isPending || rename.isPending

  return (
    <SideSheetForm
      open={mode !== null}
      onOpenChange={(o) => !o && onClose()}
      title={mode?.kind === "rename" ? t("rename_title") : t("add_title")}
      description={mode?.kind === "rename" ? undefined : t("add_body")}
      submitLabel={mode?.kind === "rename" ? t("save") : t("continue")}
      pending={pending}
      onSubmit={form.handleSubmit((v) => {
        const { name } = labelSchema.parse(v)
        if (mode?.kind === "rename") rename.mutate({ id: mode.item.id, name })
        else add.mutate(name)
      })}
    >
      <TextField
        control={form.control}
        name="name"
        label={t("name")}
        placeholder={t("name_placeholder")}
        autoFocus
      />
    </SideSheetForm>
  )
}

export function PasskeysCard() {
  const t = useTranslations("security.passkeys")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const withReauth = useReauth()
  const supported = useWebAuthnSupported()
  const [mode, setMode] = useState<Mode | null>(null)
  const [removing, setRemoving] = useState<PasskeyItem | null>(null)

  const list = useQuery({ queryKey: keys.passkeys, queryFn: () => call(api.GET("/api/v1/me/passkeys")) })
  const remove = useMutation({
    mutationFn: (id: string) =>
      withReauth(() => call(api.DELETE("/api/v1/me/passkeys/{id}", { params: { path: { id } } }))),
    onSuccess: () => {
      setRemoving(null)
      toast.success(t("removed"))
      void qc.invalidateQueries({ queryKey: keys.passkeys })
      void qc.invalidateQueries({ queryKey: keys.me })
    },
    onError: (e) => {
      setRemoving(null)
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })

  const columns = useMemo(() => {
    const h = columnHelper<PasskeyItem>()
    return h.columns([
      h.accessor("name", {
        header: () => t("col_name"),
        cell: (c) => (
          <span className="flex items-center gap-2 font-medium">
            <KeyRound className="text-muted-foreground size-4" />
            {c.getValue()}
            {c.row.original.synced ? (
              <Badge variant="outline" className="gap-1 font-normal">
                <Cloud className="size-3" /> {t("synced")}
              </Badge>
            ) : null}
          </span>
        ),
      }),
      h.accessor("created_at", {
        header: () => t("col_added"),
        sortFn: "datetime",
        cell: (c) => <DateTime value={c.getValue()} />,
      }),
      h.accessor((r) => r.last_used_at ?? "", {
        id: "last_used",
        header: () => t("col_last_used"),
        cell: (c) =>
          c.getValue() ? (
            <DateTime value={c.getValue()} relative />
          ) : (
            <span className="text-muted-foreground">{t("never")}</span>
          ),
      }),
      h.display({
        id: "actions",
        cell: (c) => (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={t("actions_for", { name: c.row.original.name })}
              >
                <MoreHorizontal />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => setMode({ kind: "rename", item: c.row.original })}>
                <Pencil /> {t("rename")}
              </DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => setRemoving(c.row.original)}>
                <Trash2 /> {t("remove")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ),
      }),
    ])
  }, [t])

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <KeyRound className="text-muted-foreground size-4" /> {t("title")}
        </CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
        <CardAction>
          <Button onClick={() => setMode({ kind: "add" })} disabled={!supported}>
            <Plus /> {t("add")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <DataTable
          label={t("title")}
          columns={columns}
          data={list.data?.items ?? undefined}
          isLoading={list.isPending}
          getRowId={(r) => r.id}
          empty={{ title: t("empty_title"), description: t("empty_body"), icon: <KeyRound /> }}
        />
      </CardContent>
      <PasskeySheet mode={mode} onClose={() => setMode(null)} />
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("remove_title")}
        description={t("remove_body")}
        confirmText={removing?.name}
        actionLabel={t("remove")}
        pending={remove.isPending}
        onConfirm={() => removing && remove.mutate(removing.id)}
      />
    </Card>
  )
}
