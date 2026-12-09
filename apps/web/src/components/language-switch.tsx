"use client"

import { Button } from "@orbiopanel/ui/components/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { Languages } from "lucide-react"
import { useRouter } from "next/navigation"
import { useLocale, useTranslations } from "next-intl"

import { isLocale, type Locale } from "@/i18n/config"
import { LOCALE_COOKIE } from "@/lib/security"

export const localeNames: Record<Locale, string> = { en: "English", hi: "हिन्दी" }

/** Writes the locale cookie (not a secret, so readable by script) and re-renders. */
export function setLocaleCookie(locale: Locale) {
  const secure = window.location.protocol === "https:" ? "; Secure" : ""
  document.cookie = `${LOCALE_COOKIE}=${locale}; Path=/; Max-Age=31536000; SameSite=Strict${secure}`
}

export function LanguageSwitch({ onChange }: { onChange?: (l: Locale) => void }) {
  const t = useTranslations("language")
  const locale = useLocale()
  const router = useRouter()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon" aria-label={t("label")} data-testid="language-switch">
          <Languages className="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuRadioGroup
          value={locale}
          onValueChange={(v) => {
            if (!isLocale(v) || v === locale) return
            setLocaleCookie(v)
            onChange?.(v)
            router.refresh()
          }}
        >
          {(Object.keys(localeNames) as Locale[]).map((l) => (
            <DropdownMenuRadioItem key={l} value={l} lang={l}>
              {localeNames[l]}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
