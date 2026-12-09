// Pure state for a streamed job, kept apart from the socket so it can be unit-tested.

export type JobStatus = "queued" | "running" | "succeeded" | "failed" | "cancelled"
export type JobLog = { id: number; at: string; level: "info" | "warn" | "error"; line: string }

export type JobEvent =
  | { type: "log"; id: number; at: string; level: string; line: string }
  | { type: "status"; status: string; progress?: number; error?: string }

export type JobState = {
  status: JobStatus
  progress: number
  error?: string
  logs: JobLog[]
  lastId: number
}

export const initialJobState: JobState = { status: "queued", progress: 0, logs: [], lastId: 0 }

const STATUSES = new Set<string>(["queued", "running", "succeeded", "failed", "cancelled"])
const LEVELS = new Set<string>(["info", "warn", "error"])
export const MAX_LINES = 5000
const MAX_LINE_LENGTH = 4000

export function isTerminal(s: JobStatus): boolean {
  return s === "succeeded" || s === "failed" || s === "cancelled"
}

/** Parses one socket message; anything malformed is dropped. */
export function parseEvent(raw: unknown): JobEvent | null {
  if (typeof raw !== "string" || raw.length > 64_000) return null
  let v: unknown
  try {
    v = JSON.parse(raw)
  } catch {
    return null
  }
  if (typeof v !== "object" || v === null) return null
  const o = v as Record<string, unknown>
  if (o.type === "log" && typeof o.id === "number" && typeof o.line === "string") {
    return {
      type: "log",
      id: o.id,
      at: typeof o.at === "string" ? o.at : "",
      level: typeof o.level === "string" ? o.level : "info",
      line: o.line,
    }
  }
  if (o.type === "status" && typeof o.status === "string") {
    return {
      type: "status",
      status: o.status,
      progress: typeof o.progress === "number" ? o.progress : undefined,
      error: typeof o.error === "string" ? o.error : undefined,
    }
  }
  return null
}

export function reduceJob(state: JobState, e: JobEvent): JobState {
  if (e.type === "log") {
    if (e.id <= state.lastId) return state // replayed after reconnect
    const log: JobLog = {
      id: e.id,
      at: e.at,
      level: LEVELS.has(e.level) ? (e.level as JobLog["level"]) : "info",
      line: e.line.slice(0, MAX_LINE_LENGTH),
    }
    const logs = state.logs.length >= MAX_LINES ? [...state.logs.slice(1), log] : [...state.logs, log]
    return { ...state, logs, lastId: e.id }
  }
  if (!STATUSES.has(e.status)) return state
  const status = e.status as JobStatus
  const progress = status === "succeeded" ? 100 : Math.min(100, Math.max(0, e.progress ?? state.progress))
  return { ...state, status, progress, error: e.error ?? state.error }
}
