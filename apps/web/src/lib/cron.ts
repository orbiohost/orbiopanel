/** Schedule presets the job form offers, and labels for known schedules. */
export const CRON_PRESETS = [
  { key: "every_minute", schedule: "* * * * *" },
  { key: "every_5_minutes", schedule: "*/5 * * * *" },
  { key: "every_15_minutes", schedule: "*/15 * * * *" },
  { key: "hourly", schedule: "0 * * * *" },
  { key: "daily", schedule: "0 3 * * *" },
  { key: "weekly", schedule: "0 3 * * 0" },
  { key: "monthly", schedule: "0 3 1 * *" },
] as const

export type CronPresetKey = (typeof CRON_PRESETS)[number]["key"]

const MACROS: Record<string, string> = {
  "@hourly": "hourly",
  "@daily": "daily",
  "@midnight": "daily",
  "@weekly": "weekly",
  "@monthly": "monthly",
  "@yearly": "yearly",
  "@annually": "yearly",
}

function normalise(s: string): string {
  return s.trim().split(/\s+/).join(" ").toLowerCase()
}

/** The preset a schedule is, if any. */
export function presetFor(schedule: string): CronPresetKey | undefined {
  const s = normalise(schedule)
  return CRON_PRESETS.find((p) => p.schedule === s)?.key
}

/** A message key in the "cron" namespace that describes the schedule, if one does. */
export function describeSchedule(schedule: string): string | undefined {
  const s = normalise(schedule)
  const preset = presetFor(s)
  if (preset) return `preset_${preset}`
  const macro = MACROS[s]
  return macro ? `macro_${macro}` : undefined
}
