"use client"

import { Field, FieldDescription, FieldError, FieldLabel } from "@orbiopanel/ui/components/field"
import { Input } from "@orbiopanel/ui/components/input"
import { useTranslations } from "next-intl"
import { useId } from "react"
import { Controller, type Control, type FieldPath, type FieldValues } from "react-hook-form"

import { PasswordInput } from "@/components/password-input"

/** Translates a zod message key from lib/schemas.ts. */
export function useValidationMessage() {
  const t = useTranslations("validation")
  return (key: string | undefined) => {
    if (!key) return undefined
    const k = key as Parameters<typeof t>[0]
    return t.has(k) ? t(k) : t("invalid")
  }
}

type Props<T extends FieldValues> = {
  control: Control<T>
  name: FieldPath<T>
  label: string
  description?: React.ReactNode
  type?: "text" | "email" | "password"
  autoComplete?: string
  inputMode?: React.HTMLAttributes<HTMLInputElement>["inputMode"]
  autoFocus?: boolean
  placeholder?: string
  /** Rendered under the input, e.g. a strength meter. */
  children?: (value: string) => React.ReactNode
}

export function TextField<T extends FieldValues>({
  control,
  name,
  label,
  description,
  type = "text",
  children,
  ...rest
}: Props<T>) {
  const id = useId()
  const msg = useValidationMessage()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field, fieldState }) => {
        const error = msg(fieldState.error?.message)
        const common = {
          ...rest,
          id,
          name: field.name,
          value: (field.value as string | undefined) ?? "",
          onChange: field.onChange,
          onBlur: field.onBlur,
          ref: field.ref,
          "aria-invalid": fieldState.invalid || undefined,
          "aria-describedby": error ? `${id}-error` : description ? `${id}-desc` : undefined,
        }
        return (
          <Field data-invalid={fieldState.invalid || undefined}>
            <FieldLabel htmlFor={id}>{label}</FieldLabel>
            {type === "password" ? <PasswordInput {...common} /> : <Input {...common} type={type} />}
            {children?.(field.value ?? "")}
            {description && !error ? (
              <FieldDescription id={`${id}-desc`}>{description}</FieldDescription>
            ) : null}
            {error ? <FieldError id={`${id}-error`}>{error}</FieldError> : null}
          </Field>
        )
      }}
    />
  )
}
