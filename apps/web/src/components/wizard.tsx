"use client"

import { Button } from "@orbiopanel/ui/components/button"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { cn } from "@orbiopanel/ui/lib/utils"
import { Check } from "lucide-react"
import { useTranslations } from "next-intl"
import { useState } from "react"

export type WizardStep = {
  id: string
  title: string
  content: React.ReactNode
  /** Runs before leaving the step; return false to stay (e.g. validation failed). */
  validate?: () => boolean | Promise<boolean>
}

/** Multi-step flow with a progress header. Used by later phases (new site, new app). */
export function Wizard({
  steps,
  onFinish,
  finishLabel,
  pending = false,
}: {
  steps: WizardStep[]
  onFinish: () => void
  finishLabel: string
  pending?: boolean
}) {
  const t = useTranslations("wizard")
  const [index, setIndex] = useState(0)
  const [checking, setChecking] = useState(false)
  const step = steps[index]
  if (!step) return null
  const last = index === steps.length - 1

  const next = async () => {
    setChecking(true)
    try {
      if (step.validate && !(await step.validate())) return
    } finally {
      setChecking(false)
    }
    if (last) onFinish()
    else setIndex(index + 1)
  }

  return (
    <div className="space-y-6">
      <ol className="flex items-center gap-2" aria-label={t("progress")}>
        {steps.map((s, i) => (
          <li
            key={s.id}
            className="flex flex-1 items-center gap-2"
            aria-current={i === index ? "step" : undefined}
          >
            <span
              className={cn(
                "flex size-7 shrink-0 items-center justify-center rounded-full border text-xs font-semibold",
                i < index && "bg-primary text-primary-foreground border-primary",
                i === index && "border-primary text-primary",
                i > index && "text-muted-foreground",
              )}
            >
              {i < index ? <Check className="size-4" aria-hidden="true" /> : i + 1}
            </span>
            <span
              className={cn(
                "hidden truncate text-sm sm:inline",
                i === index ? "font-medium" : "text-muted-foreground",
              )}
            >
              {s.title}
            </span>
            {i < steps.length - 1 ? <span aria-hidden="true" className="bg-border h-px flex-1" /> : null}
          </li>
        ))}
      </ol>
      <div>{step.content}</div>
      <div className="flex justify-between">
        <Button variant="outline" disabled={index === 0 || pending} onClick={() => setIndex(index - 1)}>
          {t("back")}
        </Button>
        <Button onClick={() => void next()} disabled={checking || pending}>
          {checking || pending ? <Spinner /> : null}
          {last ? finishLabel : t("next")}
        </Button>
      </div>
    </div>
  )
}
