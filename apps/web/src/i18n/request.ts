import { cookies } from "next/headers"
import type { AbstractIntlMessages } from "next-intl"
import { getRequestConfig } from "next-intl/server"

import { LOCALE_COOKIE } from "@/lib/security"

import { defaultLocale, isLocale } from "./config"

// No locale in the URL: the choice is a cookie, kept in step with the
// user's profile setting (see components/profile-sync.tsx).
export default getRequestConfig(async () => {
  const fromCookie = (await cookies()).get(LOCALE_COOKIE)?.value
  const locale = isLocale(fromCookie) ? fromCookie : defaultLocale
  const messages = (await import(`../../messages/${locale}.json`)) as { default: AbstractIntlMessages }
  return { locale, messages: messages.default, timeZone: "UTC" }
})
