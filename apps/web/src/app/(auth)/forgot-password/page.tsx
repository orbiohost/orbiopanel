"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { FieldGroup } from "@orbiopanel/ui/components/field"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation } from "@tanstack/react-query"
import { MailCheck } from "lucide-react"
import Link from "next/link"
import { useTranslations } from "next-intl"
import { useForm } from "react-hook-form"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { forgotSchema } from "@/lib/schemas"

export default function ForgotPasswordPage() {
  const t = useTranslations("forgot")
  const errorMessage = useErrorMessage()
  const form = useForm<z.input<typeof forgotSchema>>({
    resolver: zodResolver(forgotSchema),
    defaultValues: { email: "" },
  })
  // The API answers 202 whether or not the account exists, so this page
  // cannot be used to find out which emails are registered.
  const send = useMutation({
    mutationFn: (v: z.output<typeof forgotSchema>) =>
      call(api.POST("/api/v1/auth/password/forgot", { body: v })),
  })

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-xl">{t("title")}</CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
      </CardHeader>
      <CardContent>
        {send.isSuccess ? (
          <Alert role="status">
            <MailCheck />
            <AlertTitle>{t("sent_title")}</AlertTitle>
            <AlertDescription>{t("sent_body")}</AlertDescription>
          </Alert>
        ) : (
          <form noValidate onSubmit={form.handleSubmit((v) => send.mutate(forgotSchema.parse(v)))}>
            <FieldGroup>
              {send.isError ? (
                <Alert variant="destructive" role="alert">
                  <AlertDescription>{errorMessage(send.error)}</AlertDescription>
                </Alert>
              ) : null}
              <TextField
                control={form.control}
                name="email"
                type="email"
                label={t("email")}
                autoComplete="email"
                autoFocus
              />
              <Button type="submit" className="w-full" disabled={send.isPending}>
                {send.isPending ? <Spinner /> : null}
                {t("submit")}
              </Button>
            </FieldGroup>
          </form>
        )}
        <p className="mt-6 text-center text-sm">
          <Link
            href="/login"
            className="text-muted-foreground hover:text-foreground underline-offset-4 hover:underline"
          >
            {t("back")}
          </Link>
        </p>
      </CardContent>
    </Card>
  )
}
