"use client"

import { useTranslations } from "next-intl"

/** "user.passkey.add" -> "Added a passkey". Unknown actions fall back to the raw name. */
export function useActionLabel() {
  const t = useTranslations("audit_actions")
  return (action: string) => {
    const k = action.replaceAll(".", "_") as Parameters<typeof t>[0]
    return t.has(k) ? t(k) : action
  }
}
