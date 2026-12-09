"use client"

import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Field, FieldLabel } from "@orbiopanel/ui/components/field"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@orbiopanel/ui/components/tabs"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { KeyRound } from "lucide-react"
import { useTranslations } from "next-intl"
import { createContext, use, useCallback, useId, useRef, useState } from "react"

import { OtpInput } from "@/components/otp-input"
import { PasswordInput } from "@/components/password-input"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call, isApiError } from "@/lib/api/errors"
import { getAssertion } from "@/lib/passkey"
import { keys, useMeData } from "@/lib/queries"

type WithReauth = <T>(fn: () => Promise<T>) => Promise<T>
const Ctx = createContext<WithReauth | null>(null)

/**
 * Sensitive actions (2FA changes, passkeys, password without the old one)
 * need a sign-in confirmation from the last 5 minutes. `withReauth(fn)` runs
 * fn; if the API answers reauth_required, it asks the user to confirm and
 * then runs fn once more.
 */
export function useReauth(): WithReauth {
  const v = use(Ctx)
  if (!v) throw new Error("useReauth outside ReauthProvider")
  return v
}

export class ReauthCancelled extends Error {
  constructor() {
    super("reauth_cancelled")
  }
}

export function ReauthProvider({ children }: { children: React.ReactNode }) {
  const [open, setOpen] = useState(false)
  const pending = useRef<{ resolve: () => void; reject: (e: unknown) => void } | null>(null)

  const ask = useCallback(
    () =>
      new Promise<void>((resolve, reject) => {
        pending.current = { resolve, reject }
        setOpen(true)
      }),
    [],
  )

  const withReauth = useCallback<WithReauth>(
    async (fn) => {
      try {
        return await fn()
      } catch (e) {
        if (!isApiError(e, "reauth_required")) throw e
        await ask()
        return fn()
      }
    },
    [ask],
  )

  const close = (ok: boolean) => {
    setOpen(false)
    const p = pending.current
    pending.current = null
    if (ok) p?.resolve()
    else p?.reject(new ReauthCancelled())
  }

  return (
    <Ctx value={withReauth}>
      {children}
      <Dialog open={open} onOpenChange={(o) => !o && close(false)}>
        {open ? <ReauthDialog onDone={() => close(true)} /> : null}
      </Dialog>
    </Ctx>
  )
}

function ReauthDialog({ onDone }: { onDone: () => void }) {
  const t = useTranslations("reauth")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const me = useMeData()
  const pwId = useId()
  const [password, setPassword] = useState("")
  const [code, setCode] = useState("")

  const finish = () => {
    void qc.invalidateQueries({ queryKey: keys.me })
    onDone()
  }
  const byPassword = useMutation({
    mutationFn: (body: { password?: string; code?: string }) =>
      call(api.POST("/api/v1/auth/reauth", { body })),
    onSuccess: finish,
    onError: () => {
      setPassword("")
      setCode("")
    },
  })
  const byPasskey = useMutation({
    mutationFn: async () => {
      const opts = await call(api.POST("/api/v1/auth/reauth/passkey/options"))
      return call(api.POST("/api/v1/auth/reauth/passkey/verify", { body: await getAssertion(opts) }))
    },
    onSuccess: finish,
  })

  const methods = [
    ...(me.has_password ? (["password"] as const) : []),
    ...(me.mfa.totp ? (["totp"] as const) : []),
    ...(me.mfa.passkeys > 0 ? (["passkey"] as const) : []),
  ]
  const error = byPassword.error ?? byPasskey.error
  const busy = byPassword.isPending || byPasskey.isPending

  return (
    <DialogContent className="sm:max-w-md">
      <DialogHeader>
        <DialogTitle>{t("title")}</DialogTitle>
        <DialogDescription>{t("description")}</DialogDescription>
      </DialogHeader>
      {error ? (
        <Alert variant="destructive" role="alert">
          <AlertDescription>{errorMessage(error)}</AlertDescription>
        </Alert>
      ) : null}
      <Tabs defaultValue={methods[0]}>
        {methods.length > 1 ? (
          <TabsList className="w-full">
            {methods.map((m) => (
              <TabsTrigger key={m} value={m}>
                {t(`method_${m}`)}
              </TabsTrigger>
            ))}
          </TabsList>
        ) : null}
        <TabsContent value="password">
          <form
            className="space-y-4 pt-2"
            onSubmit={(e) => {
              e.preventDefault()
              if (password) byPassword.mutate({ password })
            }}
          >
            <Field>
              <FieldLabel htmlFor={pwId}>{t("password")}</FieldLabel>
              <PasswordInput
                id={pwId}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoComplete="current-password"
                autoFocus
              />
            </Field>
            <DialogFooter>
              <Button type="submit" disabled={busy || !password}>
                {byPassword.isPending ? <Spinner /> : null}
                {t("confirm")}
              </Button>
            </DialogFooter>
          </form>
        </TabsContent>
        <TabsContent value="totp" className="space-y-4 pt-2">
          <p className="text-muted-foreground text-sm">{t("totp_help")}</p>
          <OtpInput
            value={code}
            onChange={setCode}
            onComplete={(c) => byPassword.mutate({ code: c })}
            disabled={busy}
            aria-label={t("method_totp")}
          />
        </TabsContent>
        <TabsContent value="passkey" className="space-y-4 pt-2">
          <p className="text-muted-foreground text-sm">{t("passkey_help")}</p>
          <Button className="w-full" disabled={busy} onClick={() => byPasskey.mutate()}>
            {byPasskey.isPending ? <Spinner /> : <KeyRound />}
            {t("use_passkey")}
          </Button>
        </TabsContent>
      </Tabs>
    </DialogContent>
  )
}
