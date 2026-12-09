import { cn } from "@orbiopanel/ui/lib/utils"

export function BrandMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" aria-hidden="true" className={cn("size-8 shrink-0", className)}>
      <rect width="32" height="32" rx="8" className="fill-primary" />
      <circle cx="16" cy="16" r="6.5" fill="none" strokeWidth="2.5" className="stroke-primary-foreground" />
      <circle cx="24" cy="9" r="2.5" className="fill-primary-foreground" />
    </svg>
  )
}

export function Brand({ className }: { className?: string }) {
  return (
    <span className={cn("flex items-center gap-2.5 font-semibold tracking-tight", className)}>
      <BrandMark />
      <span className="text-lg">Orbiopanel</span>
    </span>
  )
}
