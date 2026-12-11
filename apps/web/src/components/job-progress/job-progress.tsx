"use client"

import { Badge } from "@orbiopanel/ui/components/badge"
import { Progress } from "@orbiopanel/ui/components/progress"
import { cn } from "@orbiopanel/ui/lib/utils"
import { useQueryClient } from "@tanstack/react-query"
import { CircleAlert, CircleCheck, CircleDashed, LoaderCircle, WifiOff } from "lucide-react"
import { useTranslations } from "next-intl"
import { useEffect, useReducer, useRef, useState } from "react"

import { useStoredError } from "@/hooks/use-stored-error"
import { keys } from "@/lib/queries"

import { initialJobState, isTerminal, parseEvent, reduceJob, type JobStatus } from "./job-events"

const statusIcon: Record<JobStatus, React.ReactNode> = {
  queued: <CircleDashed className="size-4" />,
  running: <LoaderCircle className="size-4 animate-spin" />,
  succeeded: <CircleCheck className="text-success size-4" />,
  failed: <CircleAlert className="text-destructive size-4" />,
  cancelled: <CircleAlert className="text-muted-foreground size-4" />,
}

/**
 * Live view of a background job: status, progress and its log, streamed over
 * a same-origin WebSocket (/ws/v1/jobs/{id}). The server replays the history
 * first, so opening this late or reconnecting shows the full log.
 */
export function JobProgress({ jobId, onDone }: { jobId: string; onDone?: (status: JobStatus) => void }) {
  const t = useTranslations("job")
  const errorText = useStoredError()
  const qc = useQueryClient()
  const [state, dispatch] = useReducer(reduceJob, initialJobState)
  const [connection, setConnection] = useState<"connecting" | "open" | "lost">("connecting")
  const logRef = useRef<HTMLDivElement>(null)
  const stick = useRef(true)
  const statusRef = useRef(state.status)
  const onDoneRef = useRef(onDone)
  useEffect(() => {
    statusRef.current = state.status
    onDoneRef.current = onDone
  })

  useEffect(() => {
    if (!/^[0-9a-f-]{36}$/.test(jobId)) return
    let ws: WebSocket | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let attempts = 0
    let stopped = false

    const connect = () => {
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:"
      ws = new WebSocket(`${proto}//${window.location.host}/ws/v1/jobs/${jobId}`)
      ws.onopen = () => {
        attempts = 0
        setConnection("open")
      }
      ws.onmessage = (m) => {
        const e = parseEvent(m.data)
        if (e) dispatch(e)
      }
      ws.onclose = (ev) => {
        if (stopped || isTerminal(statusRef.current)) return
        // 1008 = the server ended it on purpose (session gone): do not retry.
        if (ev.code === 1008 || attempts >= 5) {
          setConnection("lost")
          return
        }
        attempts++
        setConnection("connecting")
        retry = setTimeout(connect, Math.min(1000 * 2 ** attempts, 15_000))
      }
    }
    connect()
    return () => {
      stopped = true
      clearTimeout(retry)
      ws?.close()
    }
  }, [jobId])

  useEffect(() => {
    if (isTerminal(state.status)) {
      void qc.invalidateQueries({ queryKey: keys.job(jobId) })
      void qc.invalidateQueries({ queryKey: keys.notifications })
      onDoneRef.current?.(state.status)
    }
  }, [state.status, jobId, qc])

  useEffect(() => {
    const el = logRef.current
    if (el && stick.current) el.scrollTop = el.scrollHeight
  }, [state.logs.length])

  return (
    <div className="space-y-3">
      <div className="flex items-center gap-3">
        <Badge
          variant="outline"
          className="gap-1.5"
          data-testid="job-status"
          data-status={state.status}
          data-job-id={jobId}
        >
          {statusIcon[state.status]}
          {t(`status_${state.status}`)}
        </Badge>
        <Progress value={state.progress} className="flex-1" aria-label={t("progress")} />
        <span className="text-muted-foreground w-10 text-right text-sm tabular-nums">{state.progress}%</span>
      </div>
      {connection === "lost" && !isTerminal(state.status) ? (
        <p className="text-muted-foreground flex items-center gap-2 text-sm" role="status">
          <WifiOff className="size-4" /> {t("connection_lost")}
        </p>
      ) : null}
      {state.error ? (
        <p className="text-destructive text-sm" role="alert">
          {errorText(state.error)}
        </p>
      ) : null}
      <div
        ref={logRef}
        onScroll={(e) => {
          const el = e.currentTarget
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24
        }}
        className="bg-muted/50 h-72 overflow-y-auto rounded-lg border p-3 font-mono text-xs leading-relaxed"
        role="log"
        aria-live="polite"
        aria-label={t("log")}
        tabIndex={0}
      >
        {state.logs.length === 0 ? (
          <p className="text-muted-foreground">{t("waiting")}</p>
        ) : (
          state.logs.map((l) => (
            <div
              key={l.id}
              className={cn(
                "break-words whitespace-pre-wrap",
                l.level === "warn" && "text-warning",
                l.level === "error" && "text-destructive",
              )}
            >
              <span className="text-muted-foreground mr-2 select-none">{l.at ? l.at.slice(11, 19) : ""}</span>
              {l.line}
            </div>
          ))
        )}
      </div>
    </div>
  )
}
