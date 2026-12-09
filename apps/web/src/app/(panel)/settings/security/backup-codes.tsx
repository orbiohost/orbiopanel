"use client"

import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardAction, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { Copy, Download } from "lucide-react"
import { useTranslations } from "next-intl"
import { useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData } from "@/lib/queries"

/** Shows freshly issued codes once. They are never retrievable again. */
export function BackupCodesDialog({ codes, onClose }: { codes: string[] | null; onClose: () => void }) {
  const t = useTranslations("security.backup")
  const [acknowledged, setAcknowledged] = useState(false)
  const text = codes?.join("\n") ?? ""
  return (
    <Dialog
      open={codes !== null}
      onOpenChange={(o) => {
        if (!o && acknowledged) {
          setAcknowledged(false)
          onClose()
        }
      }}
    >
      <DialogContent className="sm:max-w-md" showCloseButton={acknowledged}>
        <DialogHeader>
          <DialogTitle>{t("dialog_title")}</DialogTitle>
          <DialogDescription>{t("dialog_body")}</DialogDescription>
        </DialogHeader>
        <ul
          className="bg-muted/60 grid grid-cols-2 gap-x-6 gap-y-2 rounded-lg border p-4 font-mono text-sm"
          data-testid="backup-codes"
        >
          {codes?.map((c) => (
            <li key={c} className="tracking-wider">
              {c}
            </li>
          ))}
        </ul>
        <div className="flex gap-2">
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              void navigator.clipboard.writeText(text).then(() => toast.success(t("copied")))
              setAcknowledged(true)
            }}
          >
            <Copy /> {t("copy")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              const url = URL.createObjectURL(
                new Blob([`Orbiopanel backup codes\n\n${text}\n`], { type: "text/plain" }),
              )
              const a = document.createElement("a")
              a.href = url
              a.download = "orbiopanel-backup-codes.txt"
              a.click()
              URL.revokeObjectURL(url)
              setAcknowledged(true)
            }}
          >
            <Download /> {t("download")}
          </Button>
        </div>
        <DialogFooter>
          <Button
            onClick={() => {
              setAcknowledged(false)
              onClose()
            }}
          >
            {t("saved_them")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function BackupCodesCard() {
  const t = useTranslations("security.backup")
  const errorMessage = useErrorMessage()
  const me = useMeData()
  const qc = useQueryClient()
  const withReauth = useReauth()
  const [confirm, setConfirm] = useState(false)
  const [codes, setCodes] = useState<string[] | null>(null)
  const regen = useMutation({
    mutationFn: () => withReauth(() => call(api.POST("/api/v1/me/backup-codes"))),
    onSuccess: (r) => {
      setConfirm(false)
      setCodes(r.codes ?? [])
      void qc.invalidateQueries({ queryKey: keys.me })
    },
    onError: (e) => {
      setConfirm(false)
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })

  if (!me.mfa.totp) return null
  const low = me.mfa.backup_codes_remaining <= 3

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("title")}</CardTitle>
        <CardDescription>{t("remaining", { count: me.mfa.backup_codes_remaining })}</CardDescription>
        <CardAction>
          <Button variant="outline" onClick={() => setConfirm(true)}>
            {regen.isPending ? <Spinner /> : null}
            {t("regenerate")}
          </Button>
        </CardAction>
      </CardHeader>
      {low ? (
        <div className="px-6">
          <Alert>
            <AlertDescription>{t("low")}</AlertDescription>
          </Alert>
        </div>
      ) : null}
      <ConfirmDestructive
        open={confirm}
        onOpenChange={setConfirm}
        title={t("confirm_title")}
        description={t("confirm_body")}
        actionLabel={t("regenerate")}
        pending={regen.isPending}
        onConfirm={() => regen.mutate()}
      />
      <BackupCodesDialog codes={codes} onClose={() => setCodes(null)} />
    </Card>
  )
}
