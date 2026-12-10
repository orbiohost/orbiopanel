"use client"

import "@xterm/xterm/css/xterm.css"

import { FitAddon } from "@xterm/addon-fit"
import { type ITheme, Terminal } from "@xterm/xterm"
import { getNonce } from "get-nonce"
import { useEffect, useEffectEvent, useRef } from "react"

declare global {
  // Read by our patch of @xterm/xterm (patches/), which puts it on the
  // <style> elements xterm adds so the strict CSP allows them.
  var __xtermCspNonce: string | undefined
}

export type TerminalEvent =
  | { type: "ready" }
  | { type: "input" }
  | { type: "idle_warning"; seconds: number }
  | { type: "exit"; code: number }
  | { type: "error"; code: string }
  | { type: "closed"; reason: string }

// xterm draws colours itself and cannot read the panel's CSS variables, so
// the two palettes are spelled out (checked for 4.5:1 text contrast).
const themes: Record<"light" | "dark", ITheme> = {
  light: {
    background: "#ffffff",
    foreground: "#1f2328",
    cursor: "#1f2328",
    cursorAccent: "#ffffff",
    selectionBackground: "#b6d6fd",
    black: "#1f2328",
    red: "#b42318",
    green: "#1a7f37",
    yellow: "#7d5a00",
    blue: "#0550ae",
    magenta: "#8250df",
    cyan: "#0e6f7a",
    white: "#59636e",
    brightBlack: "#59636e",
    brightRed: "#a40e26",
    brightGreen: "#116329",
    brightYellow: "#6a4a00",
    brightBlue: "#0a3069",
    brightMagenta: "#6639ba",
    brightCyan: "#0b5560",
    brightWhite: "#1f2328",
  },
  dark: {
    background: "#0d1117",
    foreground: "#e6edf3",
    cursor: "#e6edf3",
    cursorAccent: "#0d1117",
    selectionBackground: "#264f78",
    black: "#484f58",
    red: "#ff7b72",
    green: "#3fb950",
    yellow: "#d29922",
    blue: "#58a6ff",
    magenta: "#bc8cff",
    cyan: "#39c5cf",
    white: "#b1bac4",
    brightBlack: "#6e7681",
    brightRed: "#ffa198",
    brightGreen: "#56d364",
    brightYellow: "#e3b341",
    brightBlue: "#79c0ff",
    brightMagenta: "#d2a8ff",
    brightCyan: "#56d4dd",
    brightWhite: "#ffffff",
  },
}

/** The background behind the terminal, so its padding matches. */
export function terminalBackground(dark: boolean): string {
  return (dark ? themes.dark.background : themes.light.background) ?? ""
}

/**
 * An xterm.js terminal connected to /ws/v1/accounts/{id}/terminal with a
 * ticket from POST /api/v1/accounts/{id}/terminal. Binary frames are
 * terminal bytes; text frames are JSON control messages. A new ticket means
 * a new connection.
 */
export default function XtermTerminal({
  accountId,
  ticket,
  dark,
  screenReader,
  label,
  onEvent,
  onLeave,
}: {
  accountId: string
  ticket: string
  dark: boolean
  screenReader: boolean
  label: string
  onEvent: (e: TerminalEvent) => void
  /** Ctrl+Shift+L: the user wants to move focus out of the terminal. */
  onLeave: () => void
}) {
  const box = useRef<HTMLDivElement>(null)
  const term = useRef<Terminal | null>(null)
  const emit = useEffectEvent((e: TerminalEvent) => onEvent(e))
  const leave = useEffectEvent(() => onLeave())
  const initial = useEffectEvent(() => ({ dark, screenReader, label }))

  useEffect(() => {
    const el = box.current
    if (!el) return
    const opts = initial()
    globalThis.__xtermCspNonce = getNonce() ?? undefined
    const t = new Terminal({
      cursorBlink: true,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, 'Liberation Mono', monospace",
      fontSize: 14,
      scrollback: 5000,
      theme: opts.dark ? themes.dark : themes.light,
      screenReaderMode: opts.screenReader,
    })
    const fit = new FitAddon()
    t.loadAddon(fit)
    t.open(el)
    t.textarea?.setAttribute("aria-label", opts.label)
    fit.fit()
    term.current = t
    t.attachCustomKeyEventHandler((e) => {
      if (e.type === "keydown" && e.ctrlKey && e.shiftKey && e.key.toLowerCase() === "l") {
        leave()
        return false
      }
      return true
    })

    let ws: WebSocket | null = null
    let ended = false
    const end = (reason: string) => {
      if (ended) return
      ended = true
      emit({ type: "closed", reason })
    }
    const enc = new TextEncoder()
    const send = (data: Uint8Array<ArrayBuffer> | string) => {
      if (ws?.readyState === WebSocket.OPEN) ws.send(data)
    }
    const subs = [
      t.onData((d) => {
        send(enc.encode(d))
        emit({ type: "input" })
      }),
      t.onBinary((d) => send(Uint8Array.from(d, (c) => c.charCodeAt(0) & 255))),
    ]
    let resizeTimer: number | undefined
    subs.push(
      t.onResize(({ cols, rows }) => {
        window.clearTimeout(resizeTimer)
        resizeTimer = window.setTimeout(() => send(JSON.stringify({ type: "resize", cols, rows })), 100)
      }),
    )
    const ro = new ResizeObserver(() => {
      try {
        fit.fit()
      } catch {
        // Not laid out (hidden); the next resize fits it.
      }
    })
    ro.observe(el)

    // Connect on the next tick: React's development double-mount unmounts
    // at once, and a ticket is good for one connection only.
    const connect = window.setTimeout(() => {
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:"
      const q = new URLSearchParams({ ticket, cols: String(t.cols), rows: String(t.rows) })
      ws = new WebSocket(`${proto}//${window.location.host}/ws/v1/accounts/${accountId}/terminal?${q}`)
      ws.binaryType = "arraybuffer"
      ws.onmessage = (ev: MessageEvent<ArrayBuffer | string>) => {
        if (typeof ev.data !== "string") {
          t.write(new Uint8Array(ev.data))
          return
        }
        let m: Record<string, unknown>
        try {
          m = JSON.parse(ev.data) as Record<string, unknown>
        } catch {
          return
        }
        switch (m.type) {
          case "ready":
            emit({ type: "ready" })
            t.focus()
            break
          case "idle_warning":
            emit({ type: "idle_warning", seconds: Number(m.seconds) || 60 })
            break
          case "exit":
            emit({ type: "exit", code: Number(m.code) })
            break
          case "error":
            emit({ type: "error", code: String(m.code) })
            break
          case "closed":
            end(String(m.reason))
            break
        }
      }
      ws.onclose = () => end("disconnected")
    }, 0)

    return () => {
      window.clearTimeout(connect)
      window.clearTimeout(resizeTimer)
      ro.disconnect()
      for (const s of subs) s.dispose()
      if (ws) {
        ws.onclose = null
        ws.onmessage = null
        ws.close()
      }
      t.dispose()
      term.current = null
    }
  }, [accountId, ticket])

  useEffect(() => {
    if (term.current) term.current.options.theme = dark ? themes.dark : themes.light
  }, [dark])
  useEffect(() => {
    if (term.current) term.current.options.screenReaderMode = screenReader
  }, [screenReader])

  return <div ref={box} className="h-full w-full" data-testid="terminal" />
}
