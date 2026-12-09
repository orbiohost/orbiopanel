"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { FieldGroup, FieldSeparator } from "@orbiopanel/ui/components/field"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation } from "@tanstack/react-query"
import { KeyRound } from "lucide-react"
import Link from "next/link"
import { useRouter, useSearchParams } from "next/navigation"
import { useTranslations } from "next-intl"
import { useForm } from "react-hook-form"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api, setCsrfToken } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { getAssertion, useWebAuthnSupported } from "@/lib/passkey"
import { loginSchema } from "@/lib/schemas"
import { safeNextPath } from "@/lib/security"

type SessionResult = { status: "ok" | "mfa_required"; csrf_token: string }

export function useFinishLogin() {
  const router = useRouter()
  const params = useSearchParams()
  return (r: SessionResult) => {
    setCsrfToken(r.csrf_token)
    const next = safeNextPath(params.get("next"))
    if (r.status === "mfa_required") {
      const q = next === "/dashboard" ? "" : `?next=${encodeURIComponent(next)}`
      router.push(`/login/2fa${q}` as "/login/2fa")
    } else {
      // Full navigation so server components render with the new session.
      window.location.assign(next)
    }
  }
}

export function LoginForm() {
  const t = useTranslations("login")
  const errorMessage = useErrorMessage()
  const finish = useFinishLogin()
  const form = useForm<z.input<typeof loginSchema>>({
    resolver: zodResolver(loginSchema),
    defaultValues: { email: "", password: "" },
  })

  const login = useMutation({
    mutationFn: (v: z.output<typeof loginSchema>) => call(api.POST("/api/v1/auth/login", { body: v })),
    onSuccess: finish,
    onError: () => form.resetField("password"),
  })

  const passkey = useMutation({
    mutationFn: async () => {
      const opts = await call(api.POST("/api/v1/auth/passkey/login/options"))
      const body = await getAssertion(opts)
      return call(api.POST("/api/v1/auth/passkey/login/verify", { body }))
    },
    onSuccess: finish,
  })

  const webauthn = useWebAuthnSupported()
  const error = login.error ?? passkey.error
  const busy = login.isPending || passkey.isPending

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-xl">{t("title")}</CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
      </CardHeader>
      <CardContent>
        <form noValidate onSubmit={form.handleSubmit((v) => login.mutate(loginSchema.parse(v)))}>
          <FieldGroup>
            {error ? (
              <Alert variant="destructive" role="alert">
                <AlertDescription>{errorMessage(error)}</AlertDescription>
              </Alert>
            ) : null}
            <TextField
              control={form.control}
              name="email"
              type="email"
              label={t("email")}
              autoComplete="username webauthn"
              autoFocus
            />
            <TextField
              control={form.control}
              name="password"
              type="password"
              label={t("password")}
              autoComplete="current-password"
            />
            <div className="-mt-3 text-right">
              <Link
                href="/forgot-password"
                className="text-muted-foreground hover:text-foreground text-sm underline-offset-4 hover:underline"
              >
                {t("forgot")}
              </Link>
            </div>
            <Button type="submit" disabled={busy} className="w-full">
              {login.isPending ? <Spinner /> : null}
              {t("submit")}
            </Button>
            {webauthn ? (
              <>
                <FieldSeparator>{t("or")}</FieldSeparator>
                <Button
                  type="button"
                  variant="outline"
                  className="w-full"
                  disabled={busy}
                  onClick={() => passkey.mutate()}
                >
                  {passkey.isPending ? <Spinner /> : <KeyRound />}
                  {t("passkey")}
                </Button>
              </>
            ) : null}
          </FieldGroup>
        </form>
      </CardContent>
    </Card>
  )
}
