"use client"

import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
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
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Kbd } from "@orbiopanel/ui/components/kbd"
import { Label } from "@orbiopanel/ui/components/label"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { Switch } from "@orbiopanel/ui/components/switch"
import { useMutation, useQuery } from "@tanstack/react-query"
import { SquareTerminal } from "lucide-react"
import dynamic from "next/dynamic"
import { usePathname, useRouter, useSearchParams } from "next/navigation"
import { useTheme } from "next-themes"
import { useTranslations } from "next-intl"
import { useId, useMemo, useRef, useState } from "react"

import { PageHeader } from "@/components/page-header"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { ApiError, call } from "@/lib/api/errors"
import { keys, type HostingAccount } from "@/lib/queries"

import { terminalBackground, type TerminalEvent } from "./xterm-terminal"

// xterm.js is large and browser-only: load it when a terminal opens.
const XtermTerminal = dynamic(() => import("./xterm-terminal"), {
  ssr: false,
  loading: () => (
    <div className="flex h-full items-center justify-center">
      <Spinner />
    </div>
  ),
})

const REASONS = [
  "closed",
  "exited",
  "idle",
  "max_duration",
  "session_ended",
  "account_unavailable",
  "agent_error",
  "server_stopped",
  "disconnected",
] as const
type Reason = (typeof REASONS)[number]

export function TerminalView() {
  const t = useTranslations("terminal")
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const params = useSearchParams()
  const router = useRouter()
  const pathname = usePathname()
  const accounts = useQuery({ queryKey: keys.accounts, queryFn: () => call(api.GET("/api/v1/accounts")) })
  const usable = useMemo(
    () =>
      (accounts.data?.items ?? []).filter((a) => a.desired_status !== "deleted" && a.status !== "deleting"),
    [accounts.data],
  )
  const account = usable.find((a) => a.id === params.get("account")) ?? usable[0]

  return (
    <>
      <PageHeader title={tn("terminal")} description={td("terminal")} />
      {accounts.isSuccess && !account ? (
        <div className="bg-card rounded-xl border">
          <Empty className="py-16">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <SquareTerminal />
              </EmptyMedia>
              <EmptyTitle>{t("no_accounts_title")}</EmptyTitle>
              <EmptyDescription>{t("no_accounts_desc")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        </div>
      ) : account ? (
        <>
          {usable.length > 1 ? (
            <div className="mb-4 flex justify-end">
              <Select value={account.id} onValueChange={(id) => router.push(`${pathname}?account=${id}`)}>
                <SelectTrigger className="w-56" aria-label={t("account_label")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {usable.map((a) => (
                    <SelectItem key={a.id} value={a.id}>
                      {a.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          ) : null}
          <AccountTerminal key={account.id} account={account} />
        </>
      ) : null}
    </>
  )
}

type State =
  | { phase: "idle" }
  | { phase: "open"; ticket: string; ready: boolean }
  | { phase: "ended"; reason: Reason; exitCode?: number; error?: string }

function AccountTerminal({ account }: { account: HostingAccount }) {
  const t = useTranslations("terminal")
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const { resolvedTheme } = useTheme()
  const dark = resolvedTheme === "dark"
  const srId = useId()
  const [state, setState] = useState<State>({ phase: "idle" })
  const [idleSeconds, setIdleSeconds] = useState<number | null>(null)
  const [screenReader, setScreenReader] = useState(false)
  const [openError, setOpenError] = useState<string | null>(null)
  const closeButton = useRef<HTMLButtonElement>(null)
  // The exit code and agent error arrive just before "closed".
  const last = useRef<{ exitCode?: number; error?: string }>({})
  const suspended = account.status === "suspended" || account.desired_status === "suspended"

  const open = useMutation({
    mutationFn: () =>
      withReauth(() =>
        call(api.POST("/api/v1/accounts/{id}/terminal", { params: { path: { id: account.id } } })),
      ),
    onMutate: () => setOpenError(null),
    onSuccess: (res) => {
      last.current = {}
      setIdleSeconds(null)
      setState({ phase: "open", ticket: res.ticket, ready: false })
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) setOpenError(errorMessage(e))
    },
  })

  const onEvent = (e: TerminalEvent) => {
    switch (e.type) {
      case "ready":
        setState((s) => (s.phase === "open" ? { ...s, ready: true } : s))
        break
      case "input":
        setIdleSeconds(null)
        break
      case "idle_warning":
        setIdleSeconds(e.seconds)
        break
      case "exit":
        last.current.exitCode = e.code
        break
      case "error":
        last.current.error = e.code
        break
      case "closed": {
        const reason = (REASONS as readonly string[]).includes(e.reason)
          ? (e.reason as Reason)
          : "disconnected"
        setIdleSeconds(null)
        setState({ phase: "ended", reason, ...last.current })
        break
      }
    }
  }

  const close = () => {
    last.current = {}
    setIdleSeconds(null)
    setState({ phase: "ended", reason: "closed" })
  }

  const running = state.phase === "open"

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          {t("title", { name: account.name })}
          {running ? (
            <Badge variant={state.ready ? "default" : "secondary"}>
              {state.ready ? t("status_connected") : t("status_connecting")}
            </Badge>
          ) : null}
        </CardTitle>
        <CardDescription>{t("desc")}</CardDescription>
        {running ? (
          <CardAction>
            <Button ref={closeButton} variant="outline" onClick={close}>
              {t("close")}
            </Button>
          </CardAction>
        ) : null}
      </CardHeader>
      <CardContent className="space-y-4">
        {suspended ? (
          <Alert>
            <AlertDescription>{t("suspended")}</AlertDescription>
          </Alert>
        ) : null}
        {openError ? (
          <Alert variant="destructive">
            <AlertDescription>{openError}</AlertDescription>
          </Alert>
        ) : null}
        {state.phase === "ended" ? (
          <Alert variant={state.reason === "agent_error" ? "destructive" : "default"} role="status">
            <AlertTitle>{t("ended_title")}</AlertTitle>
            <AlertDescription>
              {state.error
                ? errorMessage(new ApiError(503, state.error))
                : state.reason === "exited" && state.exitCode !== undefined
                  ? t("reason_exited_code", { code: state.exitCode })
                  : t(`reason_${state.reason}`)}
            </AlertDescription>
          </Alert>
        ) : null}
        {idleSeconds !== null && running ? (
          <Alert role="alert">
            <AlertDescription>{t("idle_warning", { seconds: idleSeconds })}</AlertDescription>
          </Alert>
        ) : null}

        {running ? (
          <>
            <div
              className="h-[60vh] min-h-80 overflow-hidden rounded-lg border p-2"
              style={{ background: terminalBackground(dark) }}
            >
              <XtermTerminal
                accountId={account.id}
                ticket={state.ticket}
                dark={dark}
                screenReader={screenReader}
                label={t("input_label", { name: account.name })}
                onEvent={onEvent}
                onLeave={() => closeButton.current?.focus()}
              />
            </div>
            <div className="text-muted-foreground flex flex-wrap items-center justify-between gap-3 text-sm">
              <p>
                {t.rich("leave_hint", {
                  keys: () => (
                    <>
                      <Kbd>Ctrl</Kbd>+<Kbd>Shift</Kbd>+<Kbd>L</Kbd>
                    </>
                  ),
                })}
              </p>
              <div className="flex items-center gap-2">
                <Switch id={srId} checked={screenReader} onCheckedChange={setScreenReader} />
                <Label htmlFor={srId}>{t("screen_reader")}</Label>
              </div>
            </div>
          </>
        ) : (
          <div className="space-y-4">
            <ul className="text-muted-foreground list-disc space-y-1 ps-5 text-sm">
              <li>{t("point_container")}</li>
              <li>{t("point_reauth")}</li>
              <li>{t("point_idle")}</li>
              <li>{t("point_audit")}</li>
            </ul>
            <Button onClick={() => open.mutate()} disabled={suspended || open.isPending}>
              {open.isPending ? <Spinner /> : <SquareTerminal />}
              {state.phase === "ended" ? t("open_again") : t("open")}
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
