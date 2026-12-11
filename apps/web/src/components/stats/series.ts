export type Series = { key: string; label: string; slot: 1 | 2 }

/** Swatch classes per series slot (static, so Tailwind sees them). */
export const SWATCH = { 1: "bg-(--series-1)", 2: "bg-(--series-2)" } as const
