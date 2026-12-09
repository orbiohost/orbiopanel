"use client"

import { useFormatter, useNow } from "next-intl"
import { useSyncExternalStore } from "react"

const subscribe = () => () => undefined
// The server renders in UTC; the browser re-renders in the viewer's zone.
function useTimeZone(): string {
  return useSyncExternalStore(
    subscribe,
    () => Intl.DateTimeFormat().resolvedOptions().timeZone,
    () => "UTC",
  )
}

export function DateTime({ value, relative = false }: { value: string; relative?: boolean }) {
  const format = useFormatter()
  const timeZone = useTimeZone()
  const now = useNow({ updateInterval: relative ? 30_000 : undefined })
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return null
  const absolute = format.dateTime(date, { dateStyle: "medium", timeStyle: "short", timeZone })
  return (
    <time dateTime={value} title={relative ? absolute : undefined} suppressHydrationWarning>
      {relative ? format.relativeTime(date, now) : absolute}
    </time>
  )
}
