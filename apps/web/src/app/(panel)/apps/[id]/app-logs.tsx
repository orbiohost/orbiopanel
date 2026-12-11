"use client"

import { Badge } from "@orbiopanel/ui/components/badge"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import { Eraser, ScrollText } from "lucide-react"
import { useLocale, useTranslations } from "next-intl"
import { useEffect, useRef, useState } from "react"

/** Lines kept in the browser; older ones drop off the top. */
const MAX_LINES = 2000

type Line = { id: number; err: boolean; t: number; text: string }
type State =
  | { kind: "connecting" }
  | { kind: "live"; release: number }
  | { kind: "reconnecting" }
  | { kind: "not_running" }
  | { kind: "failed"; code: string }

type Msg = {
  type: "ready" | "line" | "end" | "error"
  release?: number
  stream?: "out" | "err"
  t?: number
  text?: string
  code?: string
}

/**
 * Live output of the app's running release (PLAN P2-D9), over a same-origin
 * WebSocket (/ws/v1/apps/{id}/logs). The server ends the stream when the
 * container stops or a deploy replaces it; the card then reconnects and
 * follows the new one.
 */
export function AppLogsCard({ appId }: { appId: string }) {
  const t = useTranslations("apps")
  const locale = useLocale()
  const [lines, setLines] = useState<Line[]>([])
  const [state, setState] = useState<State>({ kind: "connecting" })
  const [follow, setFollow] = useState(true)
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    let ws: WebSocket | null = null
    let timer: ReturnType<typeof setTimeout> | undefined
    let stopped = false
    let nextId = 0
    let first = true
    const connect = () => {
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:"
      // After a reconnect only new lines: the tail was shown already.
      ws = new WebSocket(`${proto}//${window.location.host}/ws/v1/apps/${appId}/logs?tail=${first ? 200 : 0}`)
      let ended = false
      ws.onmessage = (ev) => {
        let m: Msg
        try {
          m = JSON.parse(String(ev.data)) as Msg
        } catch {
          return
        }
        switch (m.type) {
          case "ready":
            first = false
            setState({ kind: "live", release: m.release ?? 0 })
            break
          case "line":
            setLines((ls) => {
              const next = [...ls, { id: nextId++, err: m.stream === "err", t: m.t ?? 0, text: m.text ?? "" }]
              return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next
            })
            break
          case "end":
            ended = true
            break
          case "error":
            ended = true
            setState(
              m.code === "app_not_running" ? { kind: "not_running" } : { kind: "failed", code: m.code ?? "" },
            )
            if (m.code === "app_not_running") stopped = true
            break
        }
      }
      ws.onclose = () => {
        if (stopped) return
        setState((s) => (s.kind === "failed" ? s : { kind: "reconnecting" }))
        // A replaced container reconnects quickly; a lost connection waits.
        timer = setTimeout(connect, ended ? 2_000 : 5_000)
      }
    }
    connect()
    return () => {
      stopped = true
      clearTimeout(timer)
      ws?.close()
    }
  }, [appId])

  useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [lines, follow])

  const time = (ms: number) =>
    ms > 0
      ? new Date(ms).toLocaleTimeString(locale, {
          hour: "2-digit",
          minute: "2-digit",
          second: "2-digit",
          hour12: false,
        })
      : ""

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ScrollText className="text-muted-foreground size-4" /> <h2>{t("logs_title")}</h2>
        </CardTitle>
        <CardDescription>{t("logs_desc")}</CardDescription>
        <CardAction className="flex flex-wrap items-center justify-end gap-2">
          <Button
            variant="outline"
            size="sm"
            aria-pressed={follow}
            onClick={() => setFollow((f) => !f)}
            data-testid="logs-follow"
          >
            {t("logs_follow")}
          </Button>
          <Button variant="outline" size="sm" onClick={() => setLines([])}>
            <Eraser /> {t("logs_clear")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-2">
        <p className="text-sm" role="status" data-testid="logs-state">
          {state.kind === "live" ? (
            <Badge variant="secondary">{t("logs_live", { release: state.release })}</Badge>
          ) : state.kind === "connecting" ? (
            <span className="text-muted-foreground">{t("logs_connecting")}</span>
          ) : state.kind === "reconnecting" ? (
            <span className="text-muted-foreground">{t("logs_reconnecting")}</span>
          ) : state.kind === "not_running" ? (
            <span className="text-muted-foreground">{t("logs_not_running")}</span>
          ) : (
            <span className="text-destructive">{t("logs_failed", { code: state.code })}</span>
          )}
        </p>
        {/* role="log" is polite by default; a busy app would flood screen
            readers, so new lines are not announced. */}
        <div
          ref={box}
          role="log"
          aria-live="off"
          aria-label={t("logs_title")}
          tabIndex={0}
          className="bg-muted h-80 overflow-auto rounded-md p-3 font-mono text-xs leading-relaxed"
          onWheel={() => {
            const el = box.current
            if (el && el.scrollTop + el.clientHeight < el.scrollHeight - 20) setFollow(false)
          }}
        >
          {lines.length === 0 ? (
            <p className="text-muted-foreground">{t("logs_empty")}</p>
          ) : (
            lines.map((l) => (
              <div key={l.id} className="flex gap-3 break-all whitespace-pre-wrap">
                <span className="text-muted-foreground shrink-0 tabular-nums">{time(l.t)}</span>
                <span className={l.err ? "text-warning" : undefined}>
                  {l.err ? <span className="sr-only">{t("logs_stderr")} </span> : null}
                  {l.text}
                </span>
              </div>
            ))
          )}
        </div>
      </CardContent>
    </Card>
  )
}
