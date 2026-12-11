"use client"

import type { components } from "@orbiopanel/types"
import { useQuery, useQueryClient } from "@tanstack/react-query"

import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"

export type Me = components["schemas"]["MeBody"]
export type Notification = components["schemas"]["NotifItem"]
export type SystemInfo = components["schemas"]["InfoOutBody"]
export type Job = components["schemas"]["JobBody"]
export type LogLine = components["schemas"]["LogLine"]
export type SessionItem = components["schemas"]["SessionItem"]
export type LoginItem = components["schemas"]["LoginItem"]
export type ActivityItem = components["schemas"]["ActivityItem"]
export type PasskeyItem = components["schemas"]["PasskeyItem"]
export type PanelUser = components["schemas"]["UserBody"]
export type Allowance = components["schemas"]["Allowance"]
export type HostingPackage = components["schemas"]["PackageBody"]
export type HostingAccount = components["schemas"]["AccountBody"]
export type Site = components["schemas"]["SiteBody"]
export type SiteDetail = components["schemas"]["SiteDetail"]
export type Domain = components["schemas"]["DomainBody"]
export type DnsResult = components["schemas"]["Result"]
export type Certificate = components["schemas"]["CertBody"]
export type FileEntry = components["schemas"]["FileEntryBody"]
export type TrashEntry = components["schemas"]["TrashEntryBody"]
export type CustomerDatabase = components["schemas"]["DatabaseBody"]
export type DbUser = components["schemas"]["DbUserBody"]
export type WordPress = components["schemas"]["WpBody"]
export type WpComponent = components["schemas"]["WpComponent"]
export type CronJob = components["schemas"]["CronJobBody"]
export type DNSZone = components["schemas"]["DnsZoneBody"]
export type DNSRecord = components["schemas"]["DnsRecordBody"]
export type MailDomain = components["schemas"]["MailDomainBody"]
export type Mailbox = components["schemas"]["MailboxBody"]
export type MailAlias = components["schemas"]["MailAliasBody"]
export type BackupSettings = components["schemas"]["BackupSettingsBody"]
export type BackupSnapshot = components["schemas"]["BackupSnapshotBody"]
export type SecurityCheck = components["schemas"]["SecurityCheck"]
export type FirewallBlock = components["schemas"]["FirewallBlockBody"]
export type SignIn = components["schemas"]["SignInBody"]
export type MalwareFinding = components["schemas"]["MalwareFindingBody"]
export type CrowdSecDecision = components["schemas"]["CrowdSecDecisionBody"]
export type CronRun = components["schemas"]["CronRunBody"]
export type App = components["schemas"]["AppBody"]
export type AppPreset = components["schemas"]["AppPreset"]
export type AppRuntime = components["schemas"]["RuntimeOut"]
export type AppRelease = components["schemas"]["ReleaseBody"]
export type AppEnvVar = components["schemas"]["EnvVarBody"]
export type HostPoint = components["schemas"]["HostPoint"]
export type AccountPoint = components["schemas"]["AccountPoint"]
export type AccountDisk = components["schemas"]["AccountDisk"]
export type SitePoint = components["schemas"]["SitePoint"]
export type StatsRange = "1h" | "24h" | "7d" | "30d"

export const keys = {
  me: ["me"] as const,
  users: ["users"] as const,
  allowance: (id: string) => ["users", id, "allowance"] as const,
  notifications: ["me", "notifications"] as const,
  sessions: ["me", "sessions"] as const,
  passkeys: ["me", "passkeys"] as const,
  logins: ["me", "login-history"] as const,
  activity: ["me", "activity"] as const,
  systemInfo: ["system", "info"] as const,
  accounts: ["accounts"] as const,
  packages: ["packages"] as const,
  accountUsage: (id: string) => ["accounts", id, "usage"] as const,
  sites: ["sites"] as const,
  site: (id: string) => ["sites", id] as const,
  siteOptions: ["sites", "options"] as const,
  job: (id: string) => ["jobs", id] as const,
  files: (accountId: string, dir: string) => ["files", accountId, "dir", dir] as const,
  filesAll: (accountId: string) => ["files", accountId] as const,
  fileContent: (accountId: string, path: string) => ["files", accountId, "content", path] as const,
  trash: (accountId: string) => ["files", accountId, "trash"] as const,
  databasesAll: (accountId: string) => ["databases", accountId] as const,
  databases: (accountId: string) => ["databases", accountId, "list"] as const,
  dbUsers: (accountId: string) => ["databases", accountId, "users"] as const,
  wordpress: (siteId: string) => ["sites", siteId, "wordpress"] as const,
  cron: (accountId: string) => ["cron", accountId] as const,
  dnsZones: (accountId: string) => ["dns", "zones", accountId] as const,
  backups: (accountId: string) => ["backups", accountId] as const,
  securityOverview: ["security", "overview"] as const,
  firewall: ["security", "firewall"] as const,
  signIns: ["security", "sign-ins"] as const,
  malware: (accountId: string) => ["malware", accountId] as const,
  crowdsec: ["security", "crowdsec"] as const,
  dnsZone: (id: string) => ["dns", "zone", id] as const,
  mailDomains: (accountId: string) => ["mail", "domains", accountId] as const,
  mailDomain: (id: string) => ["mail", "domain", id] as const,
  mailDNS: (id: string) => ["mail", "domain-dns", id] as const,
  cronRuns: (jobId: string) => ["cron", "runs", jobId] as const,
  cronPreview: (schedule: string) => ["cron", "preview", schedule] as const,
  apps: (accountId: string) => ["apps", accountId] as const,
  appPresets: ["apps", "presets"] as const,
  app: (id: string) => ["app", id] as const,
  appReleases: (id: string) => ["app", id, "releases"] as const,
  appDomains: (id: string) => ["app", id, "domains"] as const,
  appEnv: (id: string) => ["app", id, "env"] as const,
  hostStats: (range: string) => ["stats", "host", range] as const,
  accountStats: (id: string, range: string) => ["stats", "account", id, range] as const,
  siteStats: (id: string, range: string) => ["stats", "site", id, range] as const,
  appStats: (id: string, range: string) => ["stats", "app", id, range] as const,
  appGitAccess: (id: string) => ["apps", id, "git-access"] as const,
}

export function useMe(initial?: Me) {
  return useQuery({
    queryKey: keys.me,
    queryFn: () => call(api.GET("/api/v1/me")),
    initialData: initial,
  })
}

/** The signed-in user; the panel layout guarantees it is loaded. */
export function useMeData(): Me {
  const { data } = useMe()
  if (!data) throw new Error("useMeData used outside the panel layout")
  return data
}

export function useNotifications() {
  return useQuery({
    queryKey: keys.notifications,
    queryFn: () => call(api.GET("/api/v1/me/notifications")),
    refetchInterval: 60_000,
  })
}

export function useSystemInfo(enabled: boolean) {
  return useQuery({
    queryKey: keys.systemInfo,
    queryFn: () => call(api.GET("/api/v1/system/info")),
    enabled,
    refetchInterval: 30_000,
  })
}

export function useInvalidate() {
  const qc = useQueryClient()
  return (key: readonly unknown[]) => qc.invalidateQueries({ queryKey: key })
}
