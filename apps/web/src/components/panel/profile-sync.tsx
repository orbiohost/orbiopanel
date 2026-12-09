"use client"

import { useRouter } from "next/navigation"
import { useLocale } from "next-intl"
import { useTheme } from "next-themes"
import { useEffect, useRef } from "react"

import { setLocaleCookie } from "@/components/language-switch"
import { useMeData } from "@/lib/queries"

/**
 * The profile is the source of truth for language and theme. On first load
 * in a browser, apply the saved choices (so they follow the user across
 * devices). Later changes go through the settings page or the top bar, which
 * update both the profile and the local state.
 */
export function ProfileSync() {
  const me = useMeData()
  const locale = useLocale()
  const router = useRouter()
  const { setTheme } = useTheme()
  const done = useRef(false)

  useEffect(() => {
    if (done.current) return
    done.current = true
    setTheme(me.theme)
    if (me.locale !== locale) {
      setLocaleCookie(me.locale)
      router.refresh()
    }
  }, [me.theme, me.locale, locale, router, setTheme])

  return null
}
