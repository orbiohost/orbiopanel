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
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { cn } from "@orbiopanel/ui/lib/utils"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  Gauge,
  Mail,
  MoreHorizontal,
  Pencil,
  Plus,
  Server,
  ShieldCheck,
  ShieldOff,
  Trash2,
  UserCheck,
  UserX,
} from "lucide-react"
import { useRouter } from "next/navigation"
import { useLocale, useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { useForm, useWatch } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { SelectField, TextField } from "@/components/form-field"
import { PageHeader } from "@/components/page-header"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { SideSheetForm } from "@/components/side-sheet-form"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData, type PanelUser } from "@/lib/queries"
import { userSchema } from "@/lib/schemas"

import { AllowanceSheet } from "./allowance-sheet"

const NO_RESELLER = "none"

const statusStyle: Record<PanelUser["status"], string> = {
  active: "bg-success/15 text-success",
  invited: "bg-secondary text-secondary-foreground",
  disabled: "bg-destructive/10 text-destructive",
}

export function UsersView() {
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const t = useTranslations("users")
  const me = useMeData()
  return (
    <>
      <PageHeader title={tn("users")} description={td("users")} />
      {me.role === "user" ? (
        <Alert>
          <AlertDescription>{t("not_allowed")}</AlertDescription>
        </Alert>
      ) : (
        <UsersManager admin={me.role === "admin"} myId={me.id} />
      )}
    </>
  )
}

type Action = "disable" | "enable" | "invite" | "reset-2fa"
type Confirm = { kind: "disable" | "reset-2fa" | "delete"; user: PanelUser } | null

function UsersManager({ admin, myId }: { admin: boolean; myId: string }) {
  const t = useTranslations("users")
  const tr = useTranslations("roles")
  const errorMessage = useErrorMessage()
  const router = useRouter()
  const qc = useQueryClient()
  const withReauth = useReauth()
  const [editing, setEditing] = useState<PanelUser | "new" | null>(null)
  const [allowing, setAllowing] = useState<PanelUser | null>(null)
  const [confirm, setConfirm] = useState<Confirm>(null)

  const list = useQuery({ queryKey: keys.users, queryFn: () => call(api.GET("/api/v1/users")) })
  const users = useMemo(() => list.data?.items ?? [], [list.data])
  const refresh = () => qc.invalidateQueries({ queryKey: keys.users })
  const onError = (e: unknown) => {
    if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
  }

  const act = useMutation({
    mutationFn: ({ u, action }: { u: PanelUser; action: Action }) =>
      withReauth(() => {
        const params = { params: { path: { id: u.id } } }
        if (action === "disable") return call(api.POST("/api/v1/users/{id}/disable", params))
        if (action === "enable") return call(api.POST("/api/v1/users/{id}/enable", params))
        if (action === "invite") return call(api.POST("/api/v1/users/{id}/invite", params))
        return call(api.POST("/api/v1/users/{id}/reset-2fa", params))
      }),
    onSuccess: (_, { u, action }) => {
      toast.success(
        action === "disable"
          ? t("disabled", { name: u.name })
          : action === "enable"
            ? t("enabled", { name: u.name })
            : action === "invite"
              ? t("invited", { email: u.email })
              : t("reset_done", { name: u.name }),
      )
      void refresh()
    },
    onError,
    onSettled: () => setConfirm(null),
  })
  // mutate is stable across renders, so the columns below need not rebuild.
  const run = act.mutate

  const remove = useMutation({
    mutationFn: (u: PanelUser) =>
      withReauth(() =>
        call(
          api.DELETE("/api/v1/users/{id}", {
            params: { path: { id: u.id } },
            body: { confirm: u.email },
          }),
        ),
      ),
    onSuccess: (_, u) => {
      toast.success(t("deleted", { name: u.name }))
      void refresh()
    },
    onError,
    onSettled: () => setConfirm(null),
  })

  const columns = useMemo(() => {
    const h = columnHelper<PanelUser>()
    return h.columns([
      h.accessor((r) => `${r.name} ${r.email}`, {
        id: "user",
        header: () => t("col_user"),
        cell: (c) => {
          const u = c.row.original
          return (
            <span className="flex flex-col">
              <span className="font-medium">
                {u.name}
                {u.id === myId ? (
                  <span className="text-muted-foreground font-normal"> · {t("you")}</span>
                ) : null}
              </span>
              <span className="text-muted-foreground text-xs">{u.email}</span>
            </span>
          )
        },
      }),
      h.accessor((r) => tr(r.role), {
        id: "role",
        header: () => t("col_role"),
        cell: (c) => {
          const u = c.row.original
          return (
            <span className="flex flex-col">
              <span>{tr(u.role)}</span>
              {admin && u.reseller ? (
                <span className="text-muted-foreground text-xs">{t("via", { name: u.reseller })}</span>
              ) : u.role === "reseller" ? (
                <span className="text-muted-foreground text-xs">{t("customers", { count: u.users })}</span>
              ) : null}
            </span>
          )
        },
      }),
      h.accessor("status", {
        header: () => t("col_status"),
        cell: (c) => (
          <span className="flex items-center gap-2">
            <Badge className={cn(statusStyle[c.getValue()])}>{t(`status_${c.getValue()}`)}</Badge>
            {c.row.original.two_factor ? (
              <ShieldCheck className="text-success size-4" role="img" aria-label={t("two_factor")} />
            ) : null}
          </span>
        ),
      }),
      h.accessor("accounts", { header: () => t("col_accounts") }),
      h.accessor((r) => r.last_login ?? "", {
        id: "last_login",
        header: () => t("col_last_login"),
        cell: (c) =>
          c.row.original.last_login ? (
            <DateTime value={c.row.original.last_login} />
          ) : (
            <span className="text-muted-foreground">{t("never")}</span>
          ),
      }),
      h.display({
        id: "actions",
        cell: (c) => {
          const u = c.row.original
          if (u.id === myId) return null
          return (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" aria-label={t("actions_for", { name: u.email })}>
                  <MoreHorizontal />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setEditing(u)}>
                  <Pencil /> {t("edit")}
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() =>
                    router.push(`/settings/hosting-accounts?owner=${encodeURIComponent(u.email)}`)
                  }
                >
                  <Server /> {t("new_account")}
                </DropdownMenuItem>
                {admin && u.role === "reseller" ? (
                  <DropdownMenuItem onSelect={() => setAllowing(u)}>
                    <Gauge /> {t("allowance")}
                  </DropdownMenuItem>
                ) : null}
                {u.status === "invited" ? (
                  <DropdownMenuItem onSelect={() => run({ u, action: "invite" })}>
                    <Mail /> {t("invite_again")}
                  </DropdownMenuItem>
                ) : null}
                {u.two_factor ? (
                  <DropdownMenuItem onSelect={() => setConfirm({ kind: "reset-2fa", user: u })}>
                    <ShieldOff /> {t("reset_2fa")}
                  </DropdownMenuItem>
                ) : null}
                {u.status === "disabled" ? (
                  <DropdownMenuItem onSelect={() => run({ u, action: "enable" })}>
                    <UserCheck /> {t("enable")}
                  </DropdownMenuItem>
                ) : (
                  <DropdownMenuItem onSelect={() => setConfirm({ kind: "disable", user: u })}>
                    <UserX /> {t("disable")}
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => setConfirm({ kind: "delete", user: u })}
                >
                  <Trash2 /> {t("delete")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )
        },
      }),
    ])
  }, [t, tr, admin, myId, run, router])

  const target = confirm?.user
  const name = target?.name ?? ""
  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{admin ? t("title") : t("title_reseller")}</h2>
          </CardTitle>
          <CardDescription>{admin ? t("subtitle") : t("subtitle_reseller")}</CardDescription>
          <CardAction>
            <Button onClick={() => setEditing("new")} data-testid="add-user">
              <Plus /> {t("add")}
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent>
          {list.isError ? (
            <Alert variant="destructive">
              <AlertDescription>{errorMessage(list.error)}</AlertDescription>
            </Alert>
          ) : (
            <DataTable
              label={admin ? t("title") : t("title_reseller")}
              columns={columns}
              data={list.data ? users : undefined}
              isLoading={list.isPending}
              getRowId={(r) => r.id}
              empty={{ title: t("empty"), description: t("empty_hint") }}
            />
          )}
        </CardContent>
      </Card>

      {editing ? (
        <UserSheet
          key={editing === "new" ? "new" : editing.id}
          user={editing === "new" ? null : editing}
          admin={admin}
          resellers={users.filter((u) => u.role === "reseller")}
          onClose={() => setEditing(null)}
          onSaved={() => void refresh()}
        />
      ) : null}

      {allowing ? (
        <AllowanceSheet key={allowing.id} user={allowing} onClose={() => setAllowing(null)} />
      ) : null}

      <ConfirmDestructive
        open={confirm?.kind === "disable"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={t("confirm_disable_title", { name })}
        description={t("confirm_disable_body")}
        actionLabel={t("disable")}
        pending={act.isPending}
        onConfirm={() => target && run({ u: target, action: "disable" })}
      />
      <ConfirmDestructive
        open={confirm?.kind === "reset-2fa"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={t("confirm_reset_title", { name })}
        description={t("confirm_reset_body")}
        actionLabel={t("reset_2fa")}
        pending={act.isPending}
        onConfirm={() => target && run({ u: target, action: "reset-2fa" })}
      />
      <ConfirmDestructive
        open={confirm?.kind === "delete"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={t("confirm_delete_title", { name })}
        description={t("confirm_delete_body")}
        confirmText={target?.email}
        actionLabel={t("delete")}
        pending={remove.isPending}
        onConfirm={() => target && remove.mutate(target)}
      />
    </>
  )
}

function UserSheet({
  user,
  admin,
  resellers,
  onClose,
  onSaved,
}: {
  user: PanelUser | null
  admin: boolean
  resellers: PanelUser[]
  onClose: () => void
  onSaved: () => void
}) {
  const t = useTranslations("users")
  const tr = useTranslations("roles")
  const locale = useLocale()
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const form = useForm<z.input<typeof userSchema>>({
    resolver: zodResolver(userSchema),
    defaultValues: {
      email: user?.email ?? "",
      name: user?.name ?? "",
      role: user?.role ?? "user",
      reseller: user?.reseller_id ?? NO_RESELLER,
      locale: locale === "hi" ? "hi" : "en",
    },
  })
  const role = useWatch({ control: form.control, name: "role" })
  // Someone else's customers only go to a reseller who can sign in.
  const choices = resellers.filter(
    (r) => r.id !== user?.id && (r.status !== "disabled" || r.id === user?.reseller_id),
  )
  const save = useMutation({
    mutationFn: (v: z.output<typeof userSchema>) =>
      withReauth(() => {
        const reseller_id = v.role === "user" && v.reseller !== NO_RESELLER ? v.reseller : ""
        if (!user) {
          return call(
            api.POST("/api/v1/users", {
              body: {
                email: v.email,
                name: v.name,
                locale: v.locale,
                ...(admin ? { role: v.role, reseller_id } : {}),
              },
            }),
          )
        }
        return call(
          api.PATCH("/api/v1/users/{id}", {
            params: { path: { id: user.id } },
            // Only what changed: a new role asks who you are, a new name doesn't.
            body: {
              name: v.name,
              ...(v.role !== user.role ? { role: v.role } : {}),
              ...(reseller_id !== (user.reseller_id ?? "") ? { reseller_id } : {}),
            },
          }),
        )
      }),
    onSuccess: (_, v) => {
      toast.success(user ? t("saved") : t("invited", { email: v.email }))
      onSaved()
      onClose()
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })
  return (
    <SideSheetForm
      open
      onOpenChange={(o) => !o && onClose()}
      title={user ? t("edit_title") : t("add_title")}
      description={user ? user.email : t("add_desc")}
      submitLabel={user ? t("save") : t("add_submit")}
      pending={save.isPending}
      onSubmit={form.handleSubmit((v) => save.mutate(userSchema.parse(v)))}
    >
      {user ? null : (
        <TextField
          control={form.control}
          name="email"
          type="email"
          label={t("email")}
          autoComplete="off"
          autoFocus
        />
      )}
      <TextField control={form.control} name="name" label={t("name")} autoComplete="off" />
      {admin ? (
        <SelectField
          control={form.control}
          name="role"
          label={t("role")}
          description={t(`role_help_${role}`)}
          options={(["user", "reseller", "admin"] as const).map((r) => ({
            value: r,
            label: tr(r),
          }))}
        />
      ) : null}
      {admin && role === "user" && choices.length > 0 ? (
        <SelectField
          control={form.control}
          name="reseller"
          label={t("reseller")}
          description={t("reseller_help")}
          options={[
            { value: NO_RESELLER, label: t("no_reseller") },
            ...choices.map((r) => ({ value: r.id, label: r.name })),
          ]}
        />
      ) : null}
      {user ? null : (
        <SelectField
          control={form.control}
          name="locale"
          label={t("language")}
          options={[
            { value: "en", label: "English" },
            { value: "hi", label: "हिन्दी" },
          ]}
        />
      )}
    </SideSheetForm>
  )
}
