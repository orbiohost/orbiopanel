"use client"

import { useTranslations } from "next-intl"

import { isApiError } from "@/lib/api/errors"

/** Maps an error to a translated, user-facing sentence. Never shows raw server text. */
export function useErrorMessage() {
  const t = useTranslations("errors")
  return (e: unknown): string => {
    if (!isApiError(e)) return t("generic")
    if (e.code === "rate_limited") {
      return e.retryAfter ? t("rate_limited_wait", { seconds: e.retryAfter }) : t("rate_limited")
    }
    const key = e.code as Parameters<typeof t>[0]
    return t.has(key) ? t(key) : t("generic")
  }
}
