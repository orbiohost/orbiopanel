"use client"

import { InputOTP, InputOTPGroup, InputOTPSeparator, InputOTPSlot } from "@orbiopanel/ui/components/input-otp"

// Same as input-otp's REGEXP_ONLY_DIGITS; input-otp is a dependency of the ui package only.
const DIGITS = "^\\d+$"

/** Six-digit authenticator code. Submits by itself once complete. */
export function OtpInput({
  value,
  onChange,
  onComplete,
  disabled,
  id,
  "aria-label": ariaLabel,
}: {
  value: string
  onChange: (v: string) => void
  onComplete?: (v: string) => void
  disabled?: boolean
  id?: string
  "aria-label"?: string
}) {
  return (
    <InputOTP
      id={id}
      maxLength={6}
      pattern={DIGITS}
      inputMode="numeric"
      autoComplete="one-time-code"
      value={value}
      onChange={onChange}
      onComplete={onComplete}
      disabled={disabled}
      aria-label={ariaLabel}
      autoFocus
      containerClassName="justify-center"
    >
      <InputOTPGroup>
        <InputOTPSlot index={0} />
        <InputOTPSlot index={1} />
        <InputOTPSlot index={2} />
      </InputOTPGroup>
      <InputOTPSeparator />
      <InputOTPGroup>
        <InputOTPSlot index={3} />
        <InputOTPSlot index={4} />
        <InputOTPSlot index={5} />
      </InputOTPGroup>
    </InputOTP>
  )
}
