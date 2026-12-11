"use client"

import { Button } from "@orbiopanel/ui/components/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Label } from "@orbiopanel/ui/components/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useMutation, useQuery } from "@tanstack/react-query"
import { useFormatter, useTranslations } from "next-intl"
import { useId, useState } from "react"
import { toast } from "sonner"

import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, type Mailbox } from "@/lib/queries"

/** Brings a mailbox's mail back from a snapshot, into a new mail folder. */
export function RestoreMailboxDialog({
  mailbox,
  accountId,
  onClose,
  onStarted,
}: {
  mailbox: Mailbox
  accountId: string
  onClose: () => void
  onStarted: (jobId: string) => void
}) {
  const t = useTranslations("email")
  const tc = useTranslations("common")
  const f = useFormatter()
  const errorMessage = useErrorMessage()
  const id = useId()
  const [chosen, setChosen] = useState("")
  const backups = useQuery({
    queryKey: keys.backups(accountId),
    queryFn: () => call(api.GET("/api/v1/accounts/{id}/backups", { params: { path: { id: accountId } } })),
  })
  const snapshots = backups.data?.snapshots ?? []
  const snapshot = chosen || (snapshots[0]?.id ?? "")
  const restore = useMutation({
    mutationFn: () =>
      call(
        api.POST("/api/v1/mail/mailboxes/{id}/restore", {
          params: { path: { id: mailbox.id } },
          body: { snapshot_id: snapshot },
        }),
      ),
    onSuccess: (r) => {
      toast.success(t("restore_started"))
      onStarted(r.job.id)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("restore_title")}</DialogTitle>
          <DialogDescription>{t("restore_desc", { address: mailbox.address })}</DialogDescription>
        </DialogHeader>
        {backups.isPending ? (
          <Skeleton className="h-10 w-full" />
        ) : backups.isError ? (
          <p className="text-destructive text-sm">{errorMessage(backups.error)}</p>
        ) : snapshots.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("restore_none")}</p>
        ) : (
          <div className="space-y-1.5">
            <Label htmlFor={id}>{t("restore_snapshot")}</Label>
            <Select value={snapshot} onValueChange={setChosen}>
              <SelectTrigger id={id} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {snapshots.map((s) => (
                  <SelectItem key={s.id} value={s.id}>
                    {f.dateTime(new Date(s.created_at), { dateStyle: "medium", timeStyle: "short" })}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {tc("cancel")}
          </Button>
          <Button disabled={!snapshot || restore.isPending} onClick={() => restore.mutate()}>
            {t("restore_run")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
