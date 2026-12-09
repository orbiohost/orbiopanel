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
import { Field, FieldGroup, FieldLabel } from "@orbiopanel/ui/components/field"
import { Input } from "@orbiopanel/ui/components/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useRouter } from "next/navigation"
import { useLocale, useTranslations } from "next-intl"
import { useTheme } from "next-themes"
import { useId } from "react"
import { Controller, useForm } from "react-hook-form"
import { toast } from "sonner"
import type { z } from "zod"

import { TextField } from "@/components/form-field"
import { localeNames, setLocaleCookie } from "@/components/language-switch"
import { useUpdateProfile } from "@/components/panel/use-profile"
import { useErrorMessage } from "@/hooks/use-error-message"
import type { Locale } from "@/i18n/config"
import { useMeData } from "@/lib/queries"
import { profileSchema } from "@/lib/schemas"

export default function AccountPage() {
  const t = useTranslations("account")
  const tt = useTranslations("theme")
  const tr = useTranslations("roles")
  const errorMessage = useErrorMessage()
  const me = useMeData()
  const locale = useLocale()
  const router = useRouter()
  const { setTheme } = useTheme()
  const update = useUpdateProfile()
  const localeId = useId()
  const themeId = useId()
  const emailId = useId()

  const form = useForm<z.input<typeof profileSchema>>({
    resolver: zodResolver(profileSchema),
    values: { name: me.name, locale: me.locale, theme: me.theme },
  })

  const onSubmit = form.handleSubmit((v) => {
    update.mutate(profileSchema.parse(v), {
      onSuccess: (saved) => {
        toast.success(t("saved"))
        setTheme(saved.theme)
        if (saved.locale !== locale) {
          setLocaleCookie(saved.locale)
          router.refresh()
        }
      },
      onError: (e) => toast.error(errorMessage(e)),
    })
  })

  return (
    <Card>
      <form noValidate onSubmit={onSubmit}>
        <CardHeader>
          <CardTitle>{t("title")}</CardTitle>
          <CardDescription>{t("subtitle")}</CardDescription>
        </CardHeader>
        <CardContent className="py-6">
          <FieldGroup className="max-w-md">
            <TextField control={form.control} name="name" label={t("name")} autoComplete="name" />
            <Field>
              <FieldLabel htmlFor={emailId}>{t("email")}</FieldLabel>
              <Input id={emailId} value={me.email} readOnly disabled />
            </Field>
            <Field>
              <FieldLabel>{t("role")}</FieldLabel>
              <p className="text-sm">{tr(me.role)}</p>
            </Field>
            <Controller
              control={form.control}
              name="locale"
              render={({ field }) => (
                <Field>
                  <FieldLabel htmlFor={localeId}>{t("language")}</FieldLabel>
                  <Select value={field.value} onValueChange={field.onChange}>
                    <SelectTrigger id={localeId} className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {(Object.keys(localeNames) as Locale[]).map((l) => (
                        <SelectItem key={l} value={l} lang={l}>
                          {localeNames[l]}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </Field>
              )}
            />
            <Controller
              control={form.control}
              name="theme"
              render={({ field }) => (
                <Field>
                  <FieldLabel htmlFor={themeId}>{t("theme")}</FieldLabel>
                  <Select value={field.value} onValueChange={field.onChange}>
                    <SelectTrigger id={themeId} className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="light">{tt("light")}</SelectItem>
                      <SelectItem value="dark">{tt("dark")}</SelectItem>
                      <SelectItem value="system">{tt("system")}</SelectItem>
                    </SelectContent>
                  </Select>
                </Field>
              )}
            />
          </FieldGroup>
        </CardContent>
        <CardFooter className="justify-end border-t">
          <Button type="submit" disabled={update.isPending || !form.formState.isDirty}>
            {update.isPending ? <Spinner /> : null}
            {t("save")}
          </Button>
        </CardFooter>
      </form>
    </Card>
  )
}
