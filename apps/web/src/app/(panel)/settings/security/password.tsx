"use client"

import { zodResolver } from "@hookform/resolvers/zod"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import { FieldGroup } from "@orbiopanel/ui/components/field"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { useTranslations } from "next-intl"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { PasswordStrength } from "@/components/password-strength"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData } from "@/lib/queries"
import { changePasswordSchema } from "@/lib/schemas"

export function PasswordCard() {
  const t = useTranslations("security.password")
  const errorMessage = useErrorMessage()
  const me = useMeData()
  const qc = useQueryClient()
  const withReauth = useReauth()
  const form = useForm<z.input<typeof changePasswordSchema>>({
    resolver: zodResolver(changePasswordSchema),
    defaultValues: { current: "", password: "", confirm: "" },
  })
  const change = useMutation({
    mutationFn: (v: z.output<typeof changePasswordSchema>) =>
      withReauth(() =>
        call(
          api.POST("/api/v1/me/password", {
            body: { new_password: v.password, ...(me.has_password ? { current_password: v.current } : {}) },
          }),
        ),
      ),
    onSuccess: () => {
      form.reset()
      toast.success(t("changed"))
      void qc.invalidateQueries({ queryKey: keys.me })
      void qc.invalidateQueries({ queryKey: keys.sessions })
    },
    onError: (e) => {
      if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
    },
  })

  return (
    <Card>
      <form noValidate onSubmit={form.handleSubmit((v) => change.mutate(changePasswordSchema.parse(v)))}>
        <CardHeader>
          <CardTitle>{me.has_password ? t("title") : t("title_set")}</CardTitle>
          <CardDescription>{t("subtitle")}</CardDescription>
        </CardHeader>
        <CardContent className="py-6">
          <FieldGroup className="max-w-md">
            {me.has_password ? (
              <TextField
                control={form.control}
                name="current"
                type="password"
                label={t("current")}
                autoComplete="current-password"
              />
            ) : null}
            <TextField
              control={form.control}
              name="password"
              type="password"
              label={t("new")}
              autoComplete="new-password"
              description={t("rules")}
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
          </FieldGroup>
        </CardContent>
        <CardFooter className="justify-between gap-4 border-t">
          <p className="text-muted-foreground text-xs">{t("other_sessions")}</p>
          <Button type="submit" disabled={change.isPending}>
            {change.isPending ? <Spinner /> : null}
            {t("submit")}
          </Button>
        </CardFooter>
      </form>
    </Card>
  )
}
