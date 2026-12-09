/** 1536 -> "1.5 KiB". Binary units, as the kernel reports memory. */
export function formatBytes(n: number, locale = "en"): string {
  if (!Number.isFinite(n) || n < 0) return "–"
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"]
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  const digits = i === 0 || v >= 100 ? 0 : 1
  return `${new Intl.NumberFormat(locale, { maximumFractionDigits: digits }).format(v)} ${units[i] ?? "B"}`
}

/** Seconds -> { days, hours, minutes } for an uptime label. */
export function splitDuration(totalSeconds: number): { days: number; hours: number; minutes: number } {
  const s = Math.max(0, Math.floor(totalSeconds))
  return {
    days: Math.floor(s / 86400),
    hours: Math.floor((s % 86400) / 3600),
    minutes: Math.floor((s % 3600) / 60),
  }
}

/** A short, readable device label from a User-Agent string. Display only. */
export function describeUserAgent(ua: string): string {
  if (!ua) return ""
  // Order matters: Edge and Opera also say "Chrome", Chrome also says "Safari".
  const browsers: [string, string][] = [
    ["Edg/", "Edge"],
    ["OPR/", "Opera"],
    ["Firefox/", "Firefox"],
    ["Chrome/", "Chrome"],
    ["Safari/", "Safari"],
    ["curl/", "curl"],
  ]
  const systems: [string, string][] = [
    ["Windows", "Windows"],
    ["Android", "Android"],
    ["iPhone", "iOS"],
    ["iPad", "iOS"],
    ["Mac OS X", "macOS"],
    ["Linux", "Linux"],
  ]
  const browser = browsers.find(([needle]) => ua.includes(needle))?.[1] ?? ""
  const os = systems.find(([needle]) => ua.includes(needle))?.[1] ?? ""
  const label = [browser, os].filter(Boolean).join(" · ")
  return label || ua.slice(0, 60)
}
