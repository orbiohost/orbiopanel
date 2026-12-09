"use client"

import { cn } from "@orbiopanel/ui/lib/utils"
import { useTranslations } from "next-intl"

import { passwordStrength } from "@/lib/schemas"

const bar = ["bg-border", "bg-destructive", "bg-warning", "bg-info", "bg-success"] as const
const labels = ["empty", "too_short", "fair", "good", "strong"] as const

export function PasswordStrength({ value }: { value: string }) {
  const t = useTranslations("password_strength")
  const s = passwordStrength(value)
  return (
    <div className="flex items-center gap-3" aria-live="polite">
      <div className="flex flex-1 gap-1" aria-hidden="true">
        {[1, 2, 3, 4].map((i) => (
          <span
            key={i}
            className={cn("h-1 flex-1 rounded-full transition-colors", i <= s ? bar[s] : "bg-border")}
          />
        ))}
      </div>
      <span className="text-muted-foreground w-24 text-right text-xs">{s > 0 ? t(labels[s]) : ""}</span>
    </div>
  )
}
