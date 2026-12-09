"use client"

import { Button } from "@orbiopanel/ui/components/button"
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@orbiopanel/ui/components/empty"
import { TriangleAlert } from "lucide-react"
import { useTranslations } from "next-intl"

// Shows a calm message, never the error text (it can carry internals).
// `digest` lets an admin match the server log line.
export default function PanelError({
  error,
  reset,
}: {
  error: Error & { digest?: string }
  reset: () => void
}) {
  const t = useTranslations("error_page")
  return (
    <Empty className="py-24">
      <EmptyHeader>
        <EmptyMedia variant="icon">
          <TriangleAlert />
        </EmptyMedia>
        <EmptyTitle>{t("title")}</EmptyTitle>
        <EmptyDescription>
          {t("body")}
          {error.digest ? (
            <span className="mt-2 block font-mono text-xs">{t("reference", { digest: error.digest })}</span>
          ) : null}
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button onClick={reset}>{t("retry")}</Button>
      </EmptyContent>
    </Empty>
  )
}
