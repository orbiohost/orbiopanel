"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { FieldGroup } from "@orbiopanel/ui/components/field"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation } from "@tanstack/react-query"
import Link from "next/link"
import { useRouter } from "next/navigation"
import { useTranslations } from "next-intl"
import { useEffect, useState } from "react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { PasswordStrength } from "@/components/password-strength"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { resetSchema } from "@/lib/schemas"

/**
 * The reset link carries the token in the URL fragment (#token=...), which
 * browsers never send to servers, proxies or logs. Read it once, then wipe
 * it from the address bar and history.
 */
function useFragmentToken(): string | null | undefined {
  const [token, setToken] = useState<string | null | undefined>(undefined)
  useEffect(() => {
    const raw = new URLSearchParams(window.location.hash.slice(1)).get("token")
    const read = raw && /^[A-Za-z0-9_-]{20,128}$/.test(raw) ? raw : null
    // A second run (React's strict mode runs effects twice) finds the
    // fragment already wiped: keep the token the first run read.
    // eslint-disable-next-line react-hooks/set-state-in-effect -- reads browser-only state once on mount
    setToken((prev) => read ?? prev ?? null)
    if (window.location.hash) window.history.replaceState(null, "", window.location.pathname)
  }, [])
  return token
}

export default function ResetPasswordPage() {
  const t = useTranslations("reset")
  const errorMessage = useErrorMessage()
  const router = useRouter()
  const token = useFragmentToken()
  const form = useForm<z.input<typeof resetSchema>>({
    resolver: zodResolver(resetSchema),
    defaultValues: { password: "", confirm: "" },
  })
  const reset = useMutation({
    mutationFn: (password: string) =>
      call(api.POST("/api/v1/auth/password/reset", { body: { token: token ?? "", new_password: password } })),
    onSuccess: () => {
      toast.success(t("done"))
      router.replace("/login")
    },
  })

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-xl">{t("title")}</CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
      </CardHeader>
      <CardContent>
        {token === null ? (
          <Alert variant="destructive" role="alert">
            <AlertDescription>{t("invalid_link")}</AlertDescription>
          </Alert>
        ) : (
          <form noValidate onSubmit={form.handleSubmit((v) => reset.mutate(v.password))}>
            <FieldGroup>
              {reset.isError ? (
                <Alert variant="destructive" role="alert">
                  <AlertDescription>{errorMessage(reset.error)}</AlertDescription>
                </Alert>
              ) : null}
              <TextField
                control={form.control}
                name="password"
                type="password"
                label={t("new_password")}
                autoComplete="new-password"
                description={t("rules")}
                autoFocus
              >
                {(v) => <PasswordStrength value={v} />}
              </TextField>
              <TextField
                control={form.control}
                name="confirm"
                type="password"
                label={t("confirm")}
                autoComplete="new-password"
              />
              <Button type="submit" className="w-full" disabled={reset.isPending || token === undefined}>
                {reset.isPending ? <Spinner /> : null}
                {t("submit")}
              </Button>
            </FieldGroup>
          </form>
        )}
        <p className="mt-6 text-center text-sm">
          <Link
            href="/forgot-password"
            className="text-muted-foreground hover:text-foreground underline-offset-4 hover:underline"
          >
            {t("new_link")}
          </Link>
        </p>
      </CardContent>
    </Card>
  )
}
