"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { FieldGroup } from "@orbiopanel/ui/components/field"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@orbiopanel/ui/components/tabs"
import { useMutation, useQuery } from "@tanstack/react-query"
import { KeyRound } from "lucide-react"
import Link from "next/link"
import { useTranslations } from "next-intl"
import { useState } from "react"
import { useForm } from "react-hook-form"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { OtpInput } from "@/components/otp-input"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { getAssertion } from "@/lib/passkey"
import { backupCodeSchema } from "@/lib/schemas"

import { useFinishLogin } from "../login-form"

type Method = "totp" | "passkey" | "backup_code"

export function MfaChallenge() {
  const t = useTranslations("mfa")
  const errorMessage = useErrorMessage()
  const finish = useFinishLogin()
  const [code, setCode] = useState("")

  const methods = useQuery({
    queryKey: ["auth", "mfa"],
    queryFn: () => call(api.GET("/api/v1/auth/mfa")),
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  })

  const totp = useMutation({
    mutationFn: (c: string) => call(api.POST("/api/v1/auth/login/totp", { body: { code: c } })),
    onSuccess: finish,
    onError: () => setCode(""),
  })
  const passkey = useMutation({
    mutationFn: async () => {
      const opts = await call(api.POST("/api/v1/auth/passkey/login/options"))
      return call(api.POST("/api/v1/auth/passkey/login/verify", { body: await getAssertion(opts) }))
    },
    onSuccess: finish,
  })
  const backup = useMutation({
    mutationFn: (c: string) => call(api.POST("/api/v1/auth/login/backup-code", { body: { code: c } })),
    onSuccess: finish,
  })
  const backupForm = useForm<z.input<typeof backupCodeSchema>>({
    resolver: zodResolver(backupCodeSchema),
    defaultValues: { code: "" },
  })

  if (methods.isPending) {
    return (
      <Card>
        <CardContent className="space-y-4 py-8">
          <Skeleton className="h-6 w-2/3" />
          <Skeleton className="h-10 w-full" />
        </CardContent>
      </Card>
    )
  }
  if (methods.isError) {
    return (
      <Card>
        <CardHeader>
          <CardTitle>{t("expired_title")}</CardTitle>
          <CardDescription>{t("expired_body")}</CardDescription>
        </CardHeader>
        <CardContent>
          <Button asChild className="w-full">
            <Link href="/login">{t("back_to_login")}</Link>
          </Button>
        </CardContent>
      </Card>
    )
  }

  const available = (methods.data.methods ?? []) as Method[]
  const first: Method = available.includes("totp")
    ? "totp"
    : available.includes("passkey")
      ? "passkey"
      : "backup_code"
  const error = totp.error ?? passkey.error ?? backup.error
  const busy = totp.isPending || passkey.isPending || backup.isPending

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-xl">{t("title")}</CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
      </CardHeader>
      <CardContent>
        <Tabs defaultValue={first}>
          <TabsList className="mb-4 w-full">
            {available.includes("totp") ? <TabsTrigger value="totp">{t("tab_totp")}</TabsTrigger> : null}
            {available.includes("passkey") ? (
              <TabsTrigger value="passkey">{t("tab_passkey")}</TabsTrigger>
            ) : null}
            {available.includes("backup_code") ? (
              <TabsTrigger value="backup_code">{t("tab_backup")}</TabsTrigger>
            ) : null}
          </TabsList>

          {error ? (
            <Alert variant="destructive" role="alert" className="mb-4">
              <AlertDescription>{errorMessage(error)}</AlertDescription>
            </Alert>
          ) : null}

          <TabsContent value="totp" className="space-y-4">
            <p className="text-muted-foreground text-sm">{t("totp_help")}</p>
            <OtpInput
              value={code}
              onChange={setCode}
              onComplete={(c) => totp.mutate(c)}
              disabled={busy}
              aria-label={t("totp_label")}
            />
            <Button className="w-full" disabled={busy || code.length !== 6} onClick={() => totp.mutate(code)}>
              {totp.isPending ? <Spinner /> : null}
              {t("verify")}
            </Button>
          </TabsContent>

          <TabsContent value="passkey" className="space-y-4">
            <p className="text-muted-foreground text-sm">{t("passkey_help")}</p>
            <Button className="w-full" disabled={busy} onClick={() => passkey.mutate()}>
              {passkey.isPending ? <Spinner /> : <KeyRound />}
              {t("use_passkey")}
            </Button>
          </TabsContent>

          <TabsContent value="backup_code">
            <form
              noValidate
              onSubmit={backupForm.handleSubmit((v) => backup.mutate(backupCodeSchema.parse(v).code))}
            >
              <FieldGroup>
                <p className="text-muted-foreground text-sm">{t("backup_help")}</p>
                <TextField
                  control={backupForm.control}
                  name="code"
                  label={t("backup_label")}
                  autoComplete="off"
                  placeholder="XXXX-XXXX"
                />
                <Button type="submit" className="w-full" disabled={busy}>
                  {backup.isPending ? <Spinner /> : null}
                  {t("verify")}
                </Button>
              </FieldGroup>
            </form>
          </TabsContent>
        </Tabs>
        <p className="mt-6 text-center text-sm">
          <Link
            href="/login"
            className="text-muted-foreground hover:text-foreground underline-offset-4 hover:underline"
          >
            {t("back_to_login")}
          </Link>
        </p>
      </CardContent>
    </Card>
  )
}
