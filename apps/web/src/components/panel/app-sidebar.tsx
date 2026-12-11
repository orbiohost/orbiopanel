"use client"

import { Badge } from "@orbiopanel/ui/components/badge"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
} from "@orbiopanel/ui/components/sidebar"
import Link from "next/link"
import { usePathname } from "next/navigation"
import { useTranslations } from "next-intl"

import { BrandMark } from "@/components/brand"
import { isComingSoon, sectionFor, sectionsFor, type Section } from "@/lib/nav"
import { useMeData } from "@/lib/queries"

const groups: Section["group"][] = ["overview", "hosting", "tools", "admin"]

export function AppSidebar() {
  const t = useTranslations("nav")
  const tg = useTranslations("nav_group")
  const pathname = usePathname()
  const active = sectionFor(pathname)?.key
  const sections = sectionsFor(useMeData().role)

  return (
    <Sidebar collapsible="icon" variant="inset">
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" asChild>
              <Link href="/dashboard">
                <BrandMark className="size-7" />
                <span className="text-base font-semibold tracking-tight">Orbiopanel</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        {groups.map((g) => (
          <SidebarGroup key={g}>
            <SidebarGroupLabel>{tg(g)}</SidebarGroupLabel>
            <SidebarGroupContent>
              <SidebarMenu>
                {sections
                  .filter((s) => s.group === g)
                  .map((s) => (
                    <SidebarMenuItem key={s.key}>
                      <SidebarMenuButton asChild isActive={active === s.key} tooltip={t(s.key)}>
                        <Link href={s.href} aria-current={active === s.key ? "page" : undefined}>
                          <s.icon />
                          <span>{t(s.key)}</span>
                          {isComingSoon(s) ? (
                            <Badge
                              variant="outline"
                              className="text-muted-foreground ml-auto px-1.5 text-[10px] font-normal"
                            >
                              {t("soon")}
                            </Badge>
                          ) : null}
                        </Link>
                      </SidebarMenuButton>
                    </SidebarMenuItem>
                  ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        ))}
      </SidebarContent>
      <SidebarFooter />
      <SidebarRail />
    </Sidebar>
  )
}
