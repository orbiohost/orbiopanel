import { z } from "zod"

// Zod would otherwise probe for eval (new Function) to speed up parsing. The
// panel's CSP forbids eval, so the probe only fails and logs a CSP violation.
z.config({ jitless: true })

// Client-side form rules. They mirror the API's rules for fast feedback; the
// API re-checks everything (breached-password list, email similarity, etc).
// Messages are translation keys under "validation".

export const PASSWORD_MIN = 12
export const PASSWORD_MAX = 128

const email = z
  .string()
  .trim()
  .min(1, "required")
  .max(254, "email")
  .pipe(z.email({ error: "email" }))

/** Length in Unicode code points, the same count as the API's utf8.RuneCountInString. */
export function codePointLength(s: string): number {
  let n = 0
  // eslint-disable-next-line @typescript-eslint/no-unused-vars -- counting code points on purpose, to match the server
  for (const _ of s) n++
  return n
}

const newPassword = z
  .string()
  .refine((v) => codePointLength(v) >= PASSWORD_MIN, "password_min")
  .refine((v) => codePointLength(v) <= PASSWORD_MAX, "password_max")

export const loginSchema = z.object({
  email,
  password: z.string().min(1, "required").max(512, "password_max"),
})

/** A panel user, added by email. Editing one leaves the email as it is. */
export const userSchema = z.object({
  email,
  name: z.string().trim().min(1, "required").max(100, "name_max"),
  role: z.enum(["user", "reseller", "admin"]),
  reseller: z.string(),
  locale: z.enum(["en", "hi"]),
})

export const forgotSchema = z.object({ email })

export const resetSchema = z
  .object({ password: newPassword, confirm: z.string() })
  .refine((v) => v.password === v.confirm, { error: "password_mismatch", path: ["confirm"] })

export const changePasswordSchema = z
  .object({ current: z.string().max(512), password: newPassword, confirm: z.string() })
  .refine((v) => v.password === v.confirm, { error: "password_mismatch", path: ["confirm"] })

export const totpSchema = z.object({ code: z.string().regex(/^\d{6}$/, "otp") })

/** Accepts "K7QD-M2XP", "k7qd m2xp" or "K7QDM2XP"; the API normalises the same way. */
export const backupCodeSchema = z.object({
  code: z
    .string()
    .transform((v) => v.toUpperCase().replace(/[\s-]/g, ""))
    .pipe(z.string().regex(/^[2-9A-HJ-NP-Z]{8}$/, "backup_code")),
})

export const profileSchema = z.object({
  name: z.string().trim().min(1, "required").max(100, "name_max"),
  locale: z.enum(["en", "hi"]),
  theme: z.enum(["light", "dark", "system"]),
})

export const labelSchema = z.object({ name: z.string().trim().min(1, "required").max(64, "label_max") })

/** Password strength hint for the meter only: length and variety. Not a policy. */
export function passwordStrength(pw: string): 0 | 1 | 2 | 3 | 4 {
  const n = codePointLength(pw)
  if (n === 0) return 0
  if (n < PASSWORD_MIN) return 1
  const classes = [/[a-z]/, /[A-Z]/, /\d/, /[^A-Za-z0-9]/].filter((r) => r.test(pw)).length
  if (n >= 20 || (n >= 16 && classes >= 3)) return 4
  if (classes >= 3 || n >= 16) return 3
  return 2
}

/** Same rule as the API and the agent: ^[a-z][a-z0-9]{2,15}$. */
export const ACCOUNT_NAME_RE = /^[a-z][a-z0-9]{2,15}$/

/**
 * A host name as typed: Unicode is allowed (the API converts it to punycode
 * and checks the IDNA rules). This catches the obvious mistakes early: a URL,
 * a port, a wildcard, spaces, or a name without a dot.
 */
export const domainInput = z
  .string()
  .trim()
  .min(1, "required")
  .max(253, "domain")
  .transform((v) => v.replace(/\.$/, ""))
  .refine((v) => v.includes(".") && !/[\s/\\:@*_?#]/.test(v) && !/^[.-]|\.\.|[.-]$/.test(v), "domain")

const DOC_ROOT_SEGMENT = /^[A-Za-z0-9_-][A-Za-z0-9._-]*$/
const RESERVED_TOP = new Set(["logs", "tmp", "trash"])

/** Same rule as the API's validate.DocRoot. Empty means the default. */
export function isValidDocRoot(v: string): boolean {
  const p = v.trim().replace(/^\/+|\/+$/g, "")
  if (p === "") return true
  if (p.length > 255) return false
  const segs = p.split("/")
  if (segs.length > 16 || RESERVED_TOP.has(segs[0] ?? "")) return false
  return segs.every((s) => DOC_ROOT_SEGMENT.test(s))
}

const docRoot = z.string().trim().max(255, "doc_root").refine(isValidDocRoot, "doc_root")

/** "static" stands for "no PHP" because Select values cannot be empty. */
export const STATIC_PHP = "static"

export const siteCreateSchema = z.object({
  account_id: z.string().min(1, "required"),
  domain: domainInput,
  add_www: z.boolean(),
  php_version: z.string().min(1, "required"),
  doc_root: docRoot,
})

export const siteSettingsSchema = z.object({
  php_version: z.string().min(1, "required"),
  doc_root: z
    .string()
    .trim()
    .min(1, "required")
    .refine((v) => isValidDocRoot(v), "doc_root"),
})

export const domainAddSchema = z.object({ name: domainInput, add_www: z.boolean() })

// The API parses and checks the pair (key match, domain, expiry, key
// strength); here only the shape is checked, with the API's size limits.
export const certUploadSchema = z.object({
  certificate: z
    .string()
    .trim()
    .min(1, "required")
    .max(32768, "certificate_pem")
    .refine((v) => v.includes("-----BEGIN CERTIFICATE-----"), "certificate_pem"),
  private_key: z
    .string()
    .trim()
    .min(1, "required")
    .max(16384, "private_key_pem")
    .refine((v) => /-----BEGIN (RSA |EC )?PRIVATE KEY-----/.test(v), "private_key_pem"),
})

export const accountCreateSchema = z.object({
  name: z.string().trim().regex(ACCOUNT_NAME_RE, "account_name"),
  owner_email: z
    .string()
    .trim()
    .max(254, "email")
    .refine((v) => v === "" || z.email().safeParse(v).success, "email"),
  package_id: z.string().min(1, "required"),
})

/** The part of a database or database user name after "<account>_" (the agent's rule). */
export const DB_NAME_MAX = 32
/** A .sql or .sql.gz file in the account home, for a database import. */
export const dumpPathSchema = z.object({
  path: z
    .string()
    .trim()
    .min(1, "required")
    .max(4096, "dump_path")
    .regex(/^[^\0]*\.sql(\.gz)?$/, "dump_path")
    .refine((p) => !p.split("/").includes(".."), "dump_path"),
})

export const dbNameSchema = z.object({
  name: z
    .string()
    .trim()
    .min(1, "required")
    .max(DB_NAME_MAX, "db_name")
    .regex(/^[a-z0-9][a-z0-9_]*$/, "db_name"),
})

/** A cron job: the API checks the schedule itself (and previews it as it is typed). */
export const cronJobSchema = z.object({
  schedule: z
    .string()
    .trim()
    .min(1, "required")
    .max(128, "cron_schedule")
    .regex(/^[^\n\r]*$/, "cron_schedule"),
  command: z
    .string()
    .trim()
    .min(1, "required")
    .max(4096, "cron_command")
    // One line, no control characters except tab (the API's rule).
    // eslint-disable-next-line no-control-regex
    .regex(/^[^\x00-\x08\x0a-\x1f\x7f\u2028\u2029]*$/, "cron_command"),
  enabled: z.boolean(),
  notify_on_failure: z.boolean(),
})

/** WordPress install: the same rules as the API (wordpress_handlers.go). */
export const wpInstallSchema = z.object({
  title: z
    .string()
    .trim()
    .min(1, "required")
    .refine((v) => codePointLength(v) <= 200, "wp_title"),
  admin_user: z
    .string()
    .trim()
    .min(1, "required")
    .regex(/^[A-Za-z0-9_.@-]{1,60}$/, "wp_admin_user")
    .refine((v) => v !== "admin" && v !== "administrator", "wp_admin_user_guessable"),
  admin_email: email,
  locale: z.enum(["en_US", "hi_IN"]),
})

// One line without control characters (the API's rule for app commands).
// eslint-disable-next-line no-control-regex
const oneLine = /^[^\x00-\x08\x0a-\x1f\x7f\u2028\u2029]*$/

/** An app's settings; the API checks the same rules (validate/apps.go). */
export const appSchema = z.object({
  name: z
    .string()
    .trim()
    .regex(/^[a-z][a-z0-9-]{0,30}[a-z0-9]$/, "app_name")
    .refine((v) => !v.includes("--"), "app_name"),
  runtime_version: z.string().min(1, "required"),
  preset: z.string().min(1, "required"),
  git_url: z
    .string()
    .trim()
    .max(512, "git_url")
    .refine(
      (v) =>
        /^https:\/\/[A-Za-z0-9.-]+(:[0-9]{1,5})?(\/[A-Za-z0-9._~-]+)+\/?$/.test(v) ||
        // SSH, cloned with the app's deploy key: ssh://git@host[:port]/path or git@host:path.
        /^ssh:\/\/[a-z][a-z0-9_-]{0,31}@[A-Za-z0-9.-]+(:[0-9]{1,5})?(\/[A-Za-z0-9._~+-]+)+\/?$/.test(v) ||
        /^[a-z][a-z0-9_-]{0,31}@[A-Za-z0-9.-]+:[A-Za-z0-9._~+][A-Za-z0-9._~+-]*(\/[A-Za-z0-9._~+-]+)*\/?$/.test(
          v,
        ),
      "git_url",
    ),
  git_branch: z
    .string()
    .trim()
    .regex(/^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$/, "git_branch")
    .refine((v) => !v.includes("..") && !v.endsWith("/") && !v.endsWith(".lock"), "git_branch"),
  build_cmd: z.string().trim().max(4096, "app_command").regex(oneLine, "app_command"),
  release_cmd: z.string().trim().max(4096, "app_command").regex(oneLine, "app_command"),
  start_cmd: z.string().trim().min(1, "required").max(4096, "app_command").regex(oneLine, "app_command"),
  health_path: z
    .string()
    .trim()
    .regex(/^(\/[!-~]{0,199})?$/, "health_path"),
})

const ENV_RESERVED = new Set(["PORT", "HOME", "PATH"])

/** An app's environment variables; the API checks the same rules. A saved
 * variable whose value is left empty keeps its value. */
export const envVarsSchema = z.object({
  vars: z
    .array(
      z.object({
        name: z
          .string()
          .trim()
          .regex(/^[A-Za-z_][A-Za-z0-9_]{0,127}$/, "env_name")
          .refine(
            (v) => !ENV_RESERVED.has(v.toUpperCase()) && !v.toUpperCase().startsWith("ORBIO_"),
            "env_reserved",
          ),
        value: z
          .string()
          .max(8192, "env_value")
          .refine((v) => !v.includes("\u0000"), "env_value"),
        saved: z.boolean(),
      }),
    )
    .max(100, "env_max")
    .superRefine((vars, ctx) => {
      const seen = new Set<string>()
      vars.forEach((v, i) => {
        const n = v.name.trim()
        if (seen.has(n)) ctx.addIssue({ code: "custom", path: [i, "name"], message: "env_duplicate" })
        seen.add(n)
      })
    }),
})

// DNS (Phase 3): the API checks each record fully; these catch the obvious.
export const dnsZoneSchema = z.object({ name: domainInput, defaults: z.boolean() })

const intText = (min: number, max: number, msg: string) =>
  z
    .string()
    .trim()
    .regex(/^[0-9]{1,6}$/, msg)
    .refine((v) => Number(v) >= min && Number(v) <= max, msg)

export const dnsRecordSchema = z.object({
  name: z
    .string()
    .trim()
    .max(253, "dns_name")
    .regex(
      /^(@|\*|(\*\.)?[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?(\.[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?)*\.?)?$/,
      "dns_name",
    ),
  type: z.enum(["A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA", "NS"]),
  content: z
    .string()
    .trim()
    .min(1, "required")
    .max(4096, "dns_content")
    .regex(/^[\x20-\x7e]+$/, "dns_content"),
  ttl: intText(60, 86400, "dns_ttl"),
  priority: intText(0, 65535, "dns_priority"),
})

export const backupSettingsSchema = z.object({
  enabled: z.boolean(),
  run_time: z
    .string()
    .trim()
    .regex(/^([01][0-9]|2[0-3]):[0-5][0-9]$/, "run_time"),
  keep_daily: intText(1, 60, "keep_daily"),
  keep_weekly: intText(0, 52, "keep_weekly"),
  keep_monthly: intText(0, 36, "keep_monthly"),
})

/** A whole number in a package; empty means no limit of its own. */
const packageLimit = (min: number, max: number) =>
  z
    .string()
    .trim()
    .refine(
      (v) => v === "" || (/^[0-9]{1,9}$/.test(v) && Number(v) >= min && Number(v) <= max),
      "package_limit",
    )

export const packageSchema = z.object({
  name: z.string().trim().min(1, "required").max(60, "name_max"),
  sites: packageLimit(0, 200),
  databases: packageLimit(0, 100),
  mailboxes: packageLimit(0, 500),
  apps: packageLimit(0, 50),
  disk_mb: packageLimit(100, 104_857_600),
  memory_mb: packageLimit(128, 65_536),
  cpu_millis: packageLimit(100, 64_000),
})

/** What a reseller may give out; empty means no limit, 0 means none. */
export const allowanceSchema = z.object({
  accounts: packageLimit(0, 10_000).refine((v) => v !== "", "required"),
  disk_mb: packageLimit(0, 999_999_999),
  sites: packageLimit(0, 1_000_000),
  databases: packageLimit(0, 1_000_000),
  mailboxes: packageLimit(0, 1_000_000),
  apps: packageLimit(0, 1_000_000),
  memory_mb: packageLimit(128, 65_536),
  cpu_millis: packageLimit(100, 64_000),
})

// Email (Phase 4): the API and the agent check every address again.
export const mailDomainSchema = z.object({ name: domainInput, dns: z.boolean() })

const mailLocal = z
  .string()
  .trim()
  .toLowerCase()
  .min(1, "required")
  .max(64, "mail_local")
  .refine((v) => /^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$/.test(v) && !v.includes(".."), "mail_local")

const mailQuota = intText(1, 102400, "mail_quota")

export const mailboxSchema = z.object({ local: mailLocal, password: newPassword, quota_mb: mailQuota })

export const mailboxEditSchema = z.object({
  password: z.union([z.literal(""), newPassword]),
  quota_mb: mailQuota,
  enabled: z.boolean(),
})

/** One address per line, or separated by commas or spaces. */
export function splitAddresses(text: string): string[] {
  return text.split(/[\s,;]+/).filter(Boolean)
}

const addressCheck = z.email()

export const mailAliasSchema = z.object({
  local: z.union([z.literal("*"), mailLocal]),
  destinations: z
    .string()
    .trim()
    .min(1, "required")
    .refine((v) => splitAddresses(v).length <= 20, "mail_targets_max")
    .refine((v) => splitAddresses(v).every((a) => addressCheck.safeParse(a).success), "mail_targets"),
})
