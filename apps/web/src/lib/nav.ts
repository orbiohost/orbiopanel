import {
  Archive,
  AppWindow,
  Clock,
  Database,
  FolderOpen,
  Globe,
  LayoutDashboard,
  Mail,
  Network,
  Settings,
  ShieldCheck,
  SquareTerminal,
  Users,
  type LucideIcon,
} from "lucide-react"

import { WordPressIcon } from "@/components/icons"

export type SectionKey =
  | "dashboard"
  | "sites"
  | "wordpress"
  | "apps"
  | "email"
  | "dns"
  | "databases"
  | "files"
  | "terminal"
  | "cron"
  | "backups"
  | "security"
  | "users"
  | "settings"

export type Section = {
  key: SectionKey
  href: `/${string}`
  icon: LucideIcon | typeof WordPressIcon
  /** Roadmap phase that delivers the section; 0 means it works today. */
  phase: 0 | 1 | 2 | 3 | 4 | 5
  /** True once the section works, before its whole phase has shipped. */
  live?: true
  group: "overview" | "hosting" | "tools" | "admin"
  /** Not shown to customers. The API decides what anybody may do. */
  staff?: true
}

/** Whether a section still says "Soon" in the sidebar. */
export function isComingSoon(s: Section): boolean {
  return s.phase > 0 && !s.live
}

// The 14 sections, in sidebar order. Phases follow the roadmap in PLAN.md.
export const sections: readonly Section[] = [
  { key: "dashboard", href: "/dashboard", icon: LayoutDashboard, phase: 0, group: "overview" },
  { key: "sites", href: "/sites", icon: Globe, phase: 1, live: true, group: "hosting" },
  { key: "wordpress", href: "/wordpress", icon: WordPressIcon, phase: 1, live: true, group: "hosting" },
  { key: "apps", href: "/apps", icon: AppWindow, phase: 2, live: true, group: "hosting" },
  { key: "email", href: "/email", icon: Mail, phase: 4, live: true, group: "hosting" },
  { key: "dns", href: "/dns", icon: Network, phase: 3, live: true, group: "hosting" },
  { key: "databases", href: "/databases", icon: Database, phase: 1, live: true, group: "hosting" },
  { key: "files", href: "/files", icon: FolderOpen, phase: 1, live: true, group: "tools" },
  { key: "terminal", href: "/terminal", icon: SquareTerminal, phase: 1, live: true, group: "tools" },
  { key: "cron", href: "/cron", icon: Clock, phase: 1, live: true, group: "tools" },
  { key: "backups", href: "/backups", icon: Archive, phase: 3, live: true, group: "tools" },
  { key: "security", href: "/security", icon: ShieldCheck, phase: 3, live: true, group: "admin" },
  { key: "users", href: "/users", icon: Users, phase: 5, live: true, group: "admin", staff: true },
  { key: "settings", href: "/settings", icon: Settings, phase: 0, group: "admin" },
]

/** The sections shown to somebody with this role. */
export function sectionsFor(role: string): readonly Section[] {
  return sections.filter((s) => !s.staff || role !== "user")
}

export function sectionFor(pathname: string): Section | undefined {
  return sections.find((s) => pathname === s.href || pathname.startsWith(`${s.href}/`))
}
