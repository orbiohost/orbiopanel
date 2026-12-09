"use client"

import { SidebarInset, SidebarProvider } from "@orbiopanel/ui/components/sidebar"
import { useQueryClient } from "@tanstack/react-query"
import { useTranslations } from "next-intl"
import { useState } from "react"

import { ReauthProvider } from "@/components/reauth"
import { keys, type Me } from "@/lib/queries"

import { AppSidebar } from "./app-sidebar"
import { ProfileSync } from "./profile-sync"
import { Topbar } from "./topbar"

export function PanelShell({
  me,
  sidebarOpen,
  children,
}: {
  me: Me
  sidebarOpen: boolean
  children: React.ReactNode
}) {
  const t = useTranslations("common")
  const qc = useQueryClient()
  // Seed the cache once with what the server already fetched.
  useState(() => qc.setQueryData(keys.me, me))
  return (
    <ReauthProvider>
      <ProfileSync />
      <SidebarProvider defaultOpen={sidebarOpen}>
        <a
          href="#main"
          className="bg-background sr-only z-50 rounded-md px-3 py-2 focus:not-sr-only focus:fixed focus:top-3 focus:left-3"
        >
          {t("skip_to_content")}
        </a>
        <AppSidebar />
        <SidebarInset>
          <Topbar />
          <main id="main" tabIndex={-1} className="flex-1 px-4 py-6 outline-none md:px-8 md:py-8">
            <div className="mx-auto w-full max-w-6xl">{children}</div>
          </main>
        </SidebarInset>
      </SidebarProvider>
    </ReauthProvider>
  )
}
