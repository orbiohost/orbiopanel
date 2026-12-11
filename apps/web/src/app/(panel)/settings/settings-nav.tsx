"use client"

import { cn } from "@orbiopanel/ui/lib/utils"
import {
  Activity,
  History,
  KeyRound,
  MonitorSmartphone,
  Package,
  Server,
  Stethoscope,
  UserRound,
} from "lucide-react"
import Link from "next/link"
import { usePathname } from "next/navigation"
import { useTranslations } from "next-intl"

import { useMeData } from "@/lib/queries"

const items = [
  { href: "/settings/account", key: "account", icon: UserRound },
  { href: "/settings/security", key: "security", icon: KeyRound },
  { href: "/settings/sessions", key: "sessions", icon: MonitorSmartphone },
  { href: "/settings/login-history", key: "login_history", icon: History },
  { href: "/settings/activity", key: "activity", icon: Activity },
  { href: "/settings/hosting-accounts", key: "hosting_accounts", icon: Server, hosting: true },
  { href: "/settings/packages", key: "packages", icon: Package, hosting: true },
  { href: "/settings/diagnostics", key: "diagnostics", icon: Stethoscope, admin: true },
] as const

export function SettingsNav() {
  const t = useTranslations("settings")
  const pathname = usePathname()
  const me = useMeData()
  return (
    <nav aria-label={t("title")} className="-mx-1 flex gap-1 overflow-x-auto lg:mx-0 lg:flex-col">
      {items
        .filter((i) => ("admin" in i ? me.role === "admin" : !("hosting" in i) || me.role !== "user"))
        .map((i) => {
          const active = pathname === i.href
          return (
            <Link
              key={i.href}
              href={i.href}
              aria-current={active ? "page" : undefined}
              className={cn(
                "flex shrink-0 items-center gap-2 rounded-lg px-3 py-2 text-sm transition-colors",
                active
                  ? "bg-accent text-accent-foreground font-medium"
                  : "text-muted-foreground hover:bg-muted hover:text-foreground",
              )}
            >
              <i.icon className="size-4" />
              {t(i.key)}
            </Link>
          )
        })}
    </nav>
  )
}
