"use client"

import { Avatar, AvatarFallback } from "@orbiopanel/ui/components/avatar"
import { Button } from "@orbiopanel/ui/components/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@orbiopanel/ui/components/dropdown-menu"
import { KeyRound, LogOut, MonitorSmartphone, UserRound } from "lucide-react"
import Link from "next/link"
import { useTranslations } from "next-intl"

import { useMeData } from "@/lib/queries"

import { useLogout } from "./use-profile"

const graphemes = new Intl.Segmenter(undefined, { granularity: "grapheme" })
function firstGrapheme(s: string): string {
  return graphemes.segment(s)[Symbol.iterator]().next().value?.segment ?? ""
}

/** "Priya Sharma" -> "PS", "प्रिया" -> "प्रि". Graphemes, so Devanagari and emoji stay whole. */
export function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  const first = firstGrapheme(parts[0] ?? "") || "?"
  const last = parts.length > 1 ? firstGrapheme(parts.at(-1) ?? "") : ""
  return (first + last).toLocaleUpperCase()
}

export function UserMenu() {
  const t = useTranslations("user_menu")
  const tr = useTranslations("roles")
  const me = useMeData()
  const logout = useLogout()
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        {/* No aria-label: the accessible name must contain the visible
            initials (WCAG 2.5.3 Label in Name), so the words are added as
            screen-reader text and the name reads "AB Account menu". */}
        <Button variant="ghost" size="icon" className="rounded-full" data-testid="user-menu">
          <Avatar className="size-8">
            <AvatarFallback className="bg-primary/10 text-primary text-xs font-semibold">
              {initials(me.name)}
            </AvatarFallback>
          </Avatar>
          <span className="sr-only">{t("label")}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-64">
        <DropdownMenuLabel className="font-normal">
          <p className="truncate text-sm font-medium">{me.name}</p>
          <p className="text-muted-foreground truncate text-xs">{me.email}</p>
          <p className="text-muted-foreground mt-1 text-xs">{tr(me.role)}</p>
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem asChild>
            <Link href="/settings/account">
              <UserRound /> {t("account")}
            </Link>
          </DropdownMenuItem>
          <DropdownMenuItem asChild>
            <Link href="/settings/security">
              <KeyRound /> {t("security")}
            </Link>
          </DropdownMenuItem>
          <DropdownMenuItem asChild>
            <Link href="/settings/sessions">
              <MonitorSmartphone /> {t("sessions")}
            </Link>
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => logout.mutate()} disabled={logout.isPending}>
          <LogOut /> {t("sign_out")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
