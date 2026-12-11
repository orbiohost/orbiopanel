"use client"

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
import { Input } from "@orbiopanel/ui/components/input"
import { Label } from "@orbiopanel/ui/components/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Cloud, HardDrive } from "lucide-react"
import { useTranslations } from "next-intl"
import { useId, useState } from "react"
import { toast } from "sonner"

import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import type { BackupSnapshot } from "@/lib/queries"

const destinationKey = ["backups", "destination"] as const

function Text({
  label,
  value,
  onChange,
  help,
  type = "text",
  placeholder,
}: {
  label: string
  value: string
  onChange: (v: string) => void
  help?: string
  type?: string
  placeholder?: string
}) {
  const id = useId()
  return (
    <div className="space-y-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type={type}
        value={value}
        placeholder={placeholder}
        autoComplete="off"
        spellCheck={false}
        onChange={(e) => onChange(e.target.value)}
      />
      {help ? <p className="text-muted-foreground text-xs">{help}</p> : null}
    </div>
  )
}

/** Where the server's backups go (admins, PLAN P3-D10). */
export function DestinationCard() {
  const t = useTranslations("backups")
  const tc = useTranslations("common")
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const qc = useQueryClient()
  const kindId = useId()
  const q = useQuery({
    queryKey: destinationKey,
    queryFn: () => call(api.GET("/api/v1/backups/destination")),
  })
  const [editing, setEditing] = useState(false)
  const [form, setForm] = useState({
    kind: "local" as "local" | "s3",
    endpoint: "",
    bucket: "",
    prefix: "",
    region: "",
    access_key_id: "",
    secret_access_key: "",
  })
  const save = useMutation({
    mutationFn: () =>
      withReauth(() =>
        call(
          api.PUT("/api/v1/backups/destination", {
            body:
              form.kind === "local"
                ? { kind: "local" }
                : { ...form, secret_access_key: form.secret_access_key || undefined },
          }),
        ),
      ),
    onSuccess: () => {
      toast.success(t("dest_saved"))
      setEditing(false)
      void qc.invalidateQueries({ queryKey: destinationKey })
      void qc.invalidateQueries({ queryKey: ["backups"] })
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })
  const d = q.data
  const start = () => {
    if (!d) return
    setForm({
      kind: d.kind,
      endpoint: d.endpoint,
      bucket: d.bucket,
      prefix: d.prefix,
      region: d.region,
      access_key_id: d.access_key_id,
      secret_access_key: "",
    })
    setEditing(true)
  }
  const set = (k: keyof typeof form) => (v: string) => setForm((f) => ({ ...f, [k]: v }))
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <h2>{t("dest_title")}</h2>
          {d ? (
            <Badge variant="secondary" data-testid="destination-kind">
              {d.kind === "s3" ? <Cloud /> : <HardDrive />} {t(`dest_kind_${d.kind}`)}
            </Badge>
          ) : null}
        </CardTitle>
        <CardDescription>{t("dest_desc")}</CardDescription>
        <CardAction>
          <Button variant="outline" disabled={!d} onClick={start}>
            {t("dest_change")}
          </Button>
        </CardAction>
      </CardHeader>
      {d?.kind === "s3" ? (
        <CardContent>
          <code className="bg-muted rounded-md px-2 py-1 font-mono text-xs break-all">{d.key}</code>
        </CardContent>
      ) : null}
      <Dialog open={editing} onOpenChange={setEditing}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("dest_title")}</DialogTitle>
            <DialogDescription>{t("dest_dialog_desc")}</DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            <div className="space-y-1.5">
              <Label htmlFor={kindId}>{t("dest_kind")}</Label>
              <Select
                value={form.kind}
                onValueChange={(v) => setForm((f) => ({ ...f, kind: v as "local" | "s3" }))}
              >
                <SelectTrigger id={kindId} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="local">{t("dest_kind_local")}</SelectItem>
                  <SelectItem value="s3">{t("dest_kind_s3")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            {form.kind === "s3" ? (
              <>
                <Text
                  label={t("dest_endpoint")}
                  value={form.endpoint}
                  onChange={set("endpoint")}
                  help={t("dest_endpoint_help")}
                  placeholder="s3.eu-central-003.backblazeb2.com"
                />
                <div className="grid gap-4 sm:grid-cols-2">
                  <Text label={t("dest_bucket")} value={form.bucket} onChange={set("bucket")} />
                  <Text
                    label={t("dest_region")}
                    value={form.region}
                    onChange={set("region")}
                    placeholder="eu-central-003"
                  />
                </div>
                <Text
                  label={t("dest_prefix")}
                  value={form.prefix}
                  onChange={set("prefix")}
                  help={t("dest_prefix_help")}
                />
                <Text label={t("dest_key_id")} value={form.access_key_id} onChange={set("access_key_id")} />
                <Text
                  label={t("dest_secret")}
                  type="password"
                  value={form.secret_access_key}
                  onChange={set("secret_access_key")}
                  placeholder={d?.has_secret ? t("dest_secret_kept") : ""}
                />
              </>
            ) : null}
            <Alert>
              <AlertDescription>{t("dest_switch_note")}</AlertDescription>
            </Alert>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setEditing(false)}>
              {tc("cancel")}
            </Button>
            <Button disabled={save.isPending} onClick={() => save.mutate()}>
              {t("dest_save")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Card>
  )
}

/** Snapshots kept at an earlier destination are not listed. */
export function ElsewhereNote({ count }: { count: number }) {
  const t = useTranslations("backups")
  if (count <= 0) return null
  return (
    <Alert>
      <Cloud />
      <AlertTitle>{t("elsewhere_title", { count })}</AlertTitle>
      <AlertDescription>{t("elsewhere_desc")}</AlertDescription>
    </Alert>
  )
}

/** Load one database's dump from a snapshot over the live database. */
export function RestoreDatabaseDialog({
  snapshot,
  accountName,
  onClose,
  onStarted,
}: {
  snapshot: BackupSnapshot
  accountName: string
  onClose: () => void
  onStarted: (jobId: string) => void
}) {
  const t = useTranslations("backups")
  const tc = useTranslations("common")
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const dbId = useId()
  const confirmId = useId()
  const dbs = snapshot.databases ?? []
  const [db, setDb] = useState(dbs[0] ?? "")
  const [typed, setTyped] = useState("")
  const full = `${accountName}_${db}`
  const restore = useMutation({
    mutationFn: () =>
      withReauth(() =>
        call(
          api.POST("/api/v1/backups/{id}/restore-database", {
            params: { path: { id: snapshot.id } },
            body: { database: db },
          }),
        ),
      ),
    onSuccess: (r) => {
      toast.success(t("db_restore_started"))
      onStarted(r.job.id)
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("db_restore_title")}</DialogTitle>
          <DialogDescription>{t("db_restore_desc")}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor={dbId}>{t("db_restore_database")}</Label>
            <Select value={db} onValueChange={setDb}>
              <SelectTrigger id={dbId} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {dbs.map((n) => (
                  <SelectItem key={n} value={n}>
                    {`${accountName}_${n}`}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor={confirmId}>{t("db_restore_confirm", { name: full })}</Label>
            <Input
              id={confirmId}
              value={typed}
              autoComplete="off"
              onChange={(e) => setTyped(e.target.value)}
            />
          </div>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {tc("cancel")}
          </Button>
          <Button
            variant="destructive"
            disabled={!db || typed !== full || restore.isPending}
            onClick={() => restore.mutate()}
          >
            {t("db_restore_run")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
