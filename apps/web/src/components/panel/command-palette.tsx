"use client"

import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from "@orbiopanel/ui/components/command"
import {
  Activity,
  KeyRound,
  LogOut,
  Monitor,
  Moon,
  MonitorSmartphone,
  Server,
  Stethoscope,
  Sun,
  UserRound,
  Package,
} from "lucide-react"
import { useRouter } from "next/navigation"
import { useTranslations } from "next-intl"
import { useTheme } from "next-themes"
import { useEffect } from "react"

import type { ThemeChoice } from "@/components/theme-toggle"
import { commandScore } from "@/lib/command-filter"
import { sectionsFor } from "@/lib/nav"
import { useMeData } from "@/lib/queries"

import { useLogout, useUpdateProfile } from "./use-profile"

export function useCommandShortcut(toggle: () => void) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey) && !e.altKey) {
        e.preventDefault()
        toggle()
      }
    }
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [toggle])
}

export function CommandPalette({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const t = useTranslations("command")
  const tn = useTranslations("nav")
  const tk = useTranslations("nav_keywords")
  const router = useRouter()
  const me = useMeData()
  const { setTheme } = useTheme()
  const profile = useUpdateProfile()
  const logout = useLogout()

  const run = (fn: () => void) => () => {
    onOpenChange(false)
    fn()
  }
  const theme = (v: ThemeChoice) =>
    run(() => {
      setTheme(v)
      profile.mutate({ theme: v })
    })

  const settings = [
    { href: "/settings/account", label: t("account"), icon: UserRound, kw: ["profile", "name", "language"] },
    {
      href: "/settings/security",
      label: t("security"),
      icon: KeyRound,
      kw: ["password", "2fa", "totp", "passkey"],
    },
    {
      href: "/settings/sessions",
      label: t("sessions"),
      icon: MonitorSmartphone,
      kw: ["devices", "sign out"],
    },
    { href: "/settings/activity", label: t("activity"), icon: Activity, kw: ["audit", "log"] },
    ...(me.role !== "user"
      ? [
          {
            href: "/settings/hosting-accounts",
            label: t("hosting_accounts"),
            icon: Server,
            kw: ["hosting", "linux user", "customer"],
          },
          {
            href: "/settings/packages",
            label: t("packages"),
            icon: Package,
            kw: ["limits", "plan", "quota", "disk"],
          },
        ]
      : []),
    ...(me.role === "admin"
      ? [
          {
            href: "/settings/diagnostics",
            label: t("diagnostics"),
            icon: Stethoscope,
            kw: ["health", "check"],
          },
        ]
      : []),
  ] as const

  return (
    <CommandDialog open={open} onOpenChange={onOpenChange} title={t("title")} description={t("description")}>
      <Command filter={commandScore}>
        <CommandInput placeholder={t("placeholder")} />
        <CommandList>
          <CommandEmpty>{t("empty")}</CommandEmpty>
          <CommandGroup heading={t("go_to")}>
            {sectionsFor(me.role).map((s) => (
              <CommandItem
                key={s.key}
                value={tn(s.key)}
                keywords={[s.key, ...tk(s.key).split(",")]}
                onSelect={run(() => router.push(s.href))}
              >
                <s.icon />
                {tn(s.key)}
              </CommandItem>
            ))}
          </CommandGroup>
          <CommandSeparator />
          <CommandGroup heading={t("settings")}>
            {settings.map((s) => (
              <CommandItem
                key={s.href}
                value={s.label}
                keywords={[...s.kw]}
                onSelect={run(() => router.push(s.href))}
              >
                <s.icon />
                {s.label}
              </CommandItem>
            ))}
          </CommandGroup>
          <CommandSeparator />
          <CommandGroup heading={t("actions")}>
            <CommandItem value={t("theme_light")} keywords={["light", "theme"]} onSelect={theme("light")}>
              <Sun /> {t("theme_light")}
            </CommandItem>
            <CommandItem value={t("theme_dark")} keywords={["dark", "theme"]} onSelect={theme("dark")}>
              <Moon /> {t("theme_dark")}
            </CommandItem>
            <CommandItem
              value={t("theme_system")}
              keywords={["system", "theme", "auto"]}
              onSelect={theme("system")}
            >
              <Monitor /> {t("theme_system")}
            </CommandItem>
            <CommandItem
              value={t("sign_out")}
              keywords={["logout", "sign out"]}
              onSelect={run(() => logout.mutate())}
            >
              <LogOut /> {t("sign_out")}
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    </CommandDialog>
  )
}
