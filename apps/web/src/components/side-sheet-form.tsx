"use client"

import { Button } from "@orbiopanel/ui/components/button"
import { FieldGroup } from "@orbiopanel/ui/components/field"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@orbiopanel/ui/components/sheet"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useTranslations } from "next-intl"

/**
 * Create/edit form in a panel that slides in from the right, so the list
 * stays in view. Pair it with react-hook-form: pass `onSubmit` from
 * `form.handleSubmit(...)`.
 */
export function SideSheetForm({
  open,
  onOpenChange,
  title,
  description,
  submitLabel,
  onSubmit,
  pending = false,
  children,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: string
  submitLabel: string
  onSubmit: React.SubmitEventHandler<HTMLFormElement>
  pending?: boolean
  children: React.ReactNode
}) {
  const t = useTranslations("common")
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="flex w-full flex-col gap-0 sm:max-w-md">
        <form noValidate onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
          <SheetHeader className="border-b">
            <SheetTitle>{title}</SheetTitle>
            {description ? <SheetDescription>{description}</SheetDescription> : null}
          </SheetHeader>
          <div className="flex-1 overflow-y-auto p-4">
            <FieldGroup>{children}</FieldGroup>
          </div>
          <SheetFooter className="flex-row justify-end border-t">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={pending}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? <Spinner /> : null}
              {submitLabel}
            </Button>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  )
}
