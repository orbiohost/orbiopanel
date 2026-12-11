"use client"

import { Checkbox } from "@orbiopanel/ui/components/checkbox"
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@orbiopanel/ui/components/field"
import { Input } from "@orbiopanel/ui/components/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Textarea } from "@orbiopanel/ui/components/textarea"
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

type TextareaProps<T extends FieldValues> = {
  control: Control<T>
  name: FieldPath<T>
  label: string
  description?: React.ReactNode
  placeholder?: string
  rows?: number
  className?: string
}

/** A multi-line text field, e.g. for pasting PEM blocks. */
export function TextareaField<T extends FieldValues>({
  control,
  name,
  label,
  description,
  ...rest
}: TextareaProps<T>) {
  const id = useId()
  const msg = useValidationMessage()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field, fieldState }) => {
        const error = msg(fieldState.error?.message)
        return (
          <Field data-invalid={fieldState.invalid || undefined}>
            <FieldLabel htmlFor={id}>{label}</FieldLabel>
            <Textarea
              {...rest}
              id={id}
              name={field.name}
              value={field.value ?? ""}
              onChange={field.onChange}
              onBlur={field.onBlur}
              ref={field.ref}
              spellCheck={false}
              autoComplete="off"
              aria-invalid={fieldState.invalid || undefined}
              aria-describedby={error ? `${id}-error` : description ? `${id}-desc` : undefined}
            />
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

type SelectProps<T extends FieldValues> = {
  control: Control<T>
  name: FieldPath<T>
  label: string
  description?: React.ReactNode
  /** Values must be non-empty strings (a Radix Select rule). */
  options: { value: string; label: string }[]
  disabled?: boolean
}

export function SelectField<T extends FieldValues>({
  control,
  name,
  label,
  description,
  options,
  disabled,
}: SelectProps<T>) {
  const id = useId()
  const msg = useValidationMessage()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field, fieldState }) => {
        const error = msg(fieldState.error?.message)
        return (
          <Field data-invalid={fieldState.invalid || undefined}>
            <FieldLabel htmlFor={id}>{label}</FieldLabel>
            <Select
              name={field.name}
              value={field.value ?? ""}
              onValueChange={field.onChange}
              disabled={disabled}
            >
              <SelectTrigger
                id={id}
                ref={field.ref}
                onBlur={field.onBlur}
                className="w-full"
                aria-invalid={fieldState.invalid || undefined}
                aria-describedby={error ? `${id}-error` : description ? `${id}-desc` : undefined}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {options.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    {o.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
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

type CheckboxProps<T extends FieldValues> = {
  control: Control<T>
  name: FieldPath<T>
  label: string
  description?: React.ReactNode
}

export function CheckboxField<T extends FieldValues>({
  control,
  name,
  label,
  description,
}: CheckboxProps<T>) {
  const id = useId()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field }) => (
        <Field orientation="horizontal">
          <Checkbox
            id={id}
            name={field.name}
            ref={field.ref}
            checked={field.value === true}
            onCheckedChange={(v) => field.onChange(v === true)}
            onBlur={field.onBlur}
            aria-describedby={description ? `${id}-desc` : undefined}
          />
          <FieldContent>
            <FieldLabel htmlFor={id}>{label}</FieldLabel>
            {description ? <FieldDescription id={`${id}-desc`}>{description}</FieldDescription> : null}
          </FieldContent>
        </Field>
      )}
    />
  )
}
