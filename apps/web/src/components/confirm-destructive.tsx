"use client"

import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@orbiopanel/ui/components/alert-dialog"
import { Button } from "@orbiopanel/ui/components/button"
import { Field, FieldLabel } from "@orbiopanel/ui/components/field"
import { Input } from "@orbiopanel/ui/components/input"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useTranslations } from "next-intl"
import { useId, useState } from "react"

/**
 * Confirmation for actions that destroy or cut off something. When
 * `confirmText` is set the user must type it exactly (e.g. the site's
 * domain) before the button unlocks, which stops slips on the wrong row.
 */
export function ConfirmDestructive({
  open,
  onOpenChange,
  title,
  description,
  confirmText,
  actionLabel,
  onConfirm,
  pending = false,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description: React.ReactNode
  confirmText?: string
  actionLabel: string
  onConfirm: () => void
  pending?: boolean
}) {
  const t = useTranslations("confirm")
  const id = useId()
  const [typed, setTyped] = useState("")
  const ready = !confirmText || typed === confirmText

  return (
    <AlertDialog
      open={open}
      onOpenChange={(o) => {
        if (!o) setTyped("")
        onOpenChange(o)
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        {confirmText ? (
          <Field>
            <FieldLabel htmlFor={id}>
              {t.rich("type_to_confirm", {
                text: confirmText,
                code: (chunks) => <code className="bg-muted rounded px-1 py-0.5 text-xs">{chunks}</code>,
              })}
            </FieldLabel>
            <Input
              id={id}
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              autoComplete="off"
              spellCheck={false}
            />
          </Field>
        ) : null}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>{t("cancel")}</AlertDialogCancel>
          {/* A plain button, not AlertDialogAction, so the dialog stays open until the request finishes. */}
          <Button variant="destructive" disabled={!ready || pending} onClick={onConfirm}>
            {pending ? <Spinner /> : null}
            {actionLabel}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
