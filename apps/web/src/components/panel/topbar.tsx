"use client"

import { Button } from "@orbiopanel/ui/components/button"
import { Kbd, KbdGroup } from "@orbiopanel/ui/components/kbd"
import { Separator } from "@orbiopanel/ui/components/separator"
import { SidebarTrigger } from "@orbiopanel/ui/components/sidebar"
import { Search } from "lucide-react"
import { usePathname } from "next/navigation"
import { useTranslations } from "next-intl"
import { useState } from "react"

import { LanguageSwitch } from "@/components/language-switch"
import { ThemeToggle } from "@/components/theme-toggle"
import { sectionFor } from "@/lib/nav"

import { CommandPalette, useCommandShortcut } from "./command-palette"
import { NotificationsMenu } from "./notifications-menu"
import { useUpdateProfile } from "./use-profile"
import { UserMenu } from "./user-menu"

export function Topbar() {
  const t = useTranslations("topbar")
  const tn = useTranslations("nav")
  const pathname = usePathname()
  const section = sectionFor(pathname)
  const profile = useUpdateProfile()
  const [open, setOpen] = useState(false)
  const toggle = () => setOpen((o) => !o)
  useCommandShortcut(toggle)

  return (
    <header className="bg-background/80 sticky top-0 z-20 flex h-14 shrink-0 items-center gap-2 border-b px-3 backdrop-blur md:px-4">
      <SidebarTrigger aria-label={t("toggle_sidebar")} />
      <Separator orientation="vertical" className="mx-1 h-5!" />
      <span className="truncate text-sm font-medium">{section ? tn(section.key) : null}</span>
      <div className="ml-auto flex items-center gap-1">
        <Button
          variant="outline"
          size="sm"
          className="text-muted-foreground hidden w-56 justify-between font-normal sm:flex"
          onClick={() => setOpen(true)}
        >
          <span className="flex items-center gap-2">
            <Search className="size-4" />
            {t("search")}
          </span>
          <KbdGroup>
            <Kbd>Ctrl</Kbd>
            <Kbd>K</Kbd>
          </KbdGroup>
        </Button>
        <Button
          variant="ghost"
          size="icon"
          className="sm:hidden"
          aria-label={t("search")}
          onClick={() => setOpen(true)}
        >
          <Search className="size-4" />
        </Button>
        <LanguageSwitch onChange={(locale) => profile.mutate({ locale })} />
        <ThemeToggle onChange={(theme) => profile.mutate({ theme })} />
        <NotificationsMenu />
        <UserMenu />
      </div>
      <CommandPalette open={open} onOpenChange={setOpen} />
    </header>
  )
}
