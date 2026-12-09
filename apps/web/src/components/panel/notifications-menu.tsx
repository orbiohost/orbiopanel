"use client"

import { Button } from "@orbiopanel/ui/components/button"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { Popover, PopoverContent, PopoverTrigger } from "@orbiopanel/ui/components/popover"
import { ScrollArea } from "@orbiopanel/ui/components/scroll-area"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { cn } from "@orbiopanel/ui/lib/utils"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { Bell, BellOff } from "lucide-react"
import Link from "next/link"
import { useTranslations } from "next-intl"

import { DateTime } from "@/components/date-time"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useNotifications, type Notification } from "@/lib/queries"

// Only same-origin paths from the API are used as links.
function safeLink(link: string | undefined): string | null {
  return link && link.startsWith("/") && !link.startsWith("//") ? link : null
}

export function NotificationList({ items, compact = false }: { items: Notification[]; compact?: boolean }) {
  return (
    <ul className="divide-y">
      {items.map((n) => {
        const href = safeLink(n.link)
        const body = (
          <div className="flex gap-3 px-4 py-3">
            <span
              aria-hidden="true"
              className={cn(
                "mt-1.5 size-2 shrink-0 rounded-full",
                n.read_at ? "bg-transparent" : "bg-primary",
              )}
            />
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium">{n.title}</p>
              <p className={cn("text-muted-foreground text-sm", compact && "line-clamp-2")}>{n.body}</p>
              <p className="text-muted-foreground mt-1 text-xs">
                <DateTime value={n.created_at} relative />
              </p>
            </div>
          </div>
        )
        return (
          <li key={n.id}>
            {href ? (
              <Link href={href} className="hover:bg-accent block">
                {body}
              </Link>
            ) : (
              body
            )}
          </li>
        )
      })}
    </ul>
  )
}

export function NotificationsMenu() {
  const t = useTranslations("notifications")
  const qc = useQueryClient()
  const q = useNotifications()
  const unread = q.data?.unread ?? 0
  const items = q.data?.items ?? []
  const markAll = useMutation({
    mutationFn: () => call(api.POST("/api/v1/me/notifications/read", { body: { all: true } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.notifications }),
  })

  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          className="relative"
          aria-label={unread > 0 ? t("label_unread", { count: unread }) : t("label")}
        >
          <Bell className="size-4" />
          {unread > 0 ? (
            <span className="bg-primary text-primary-foreground absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full px-1 text-[10px] font-semibold">
              {unread > 99 ? "99+" : unread}
            </span>
          ) : null}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-96 p-0">
        <div className="flex items-center justify-between border-b px-4 py-3">
          <p className="text-sm font-semibold">{t("title")}</p>
          <Button
            variant="ghost"
            size="xs"
            disabled={unread === 0 || markAll.isPending}
            onClick={() => markAll.mutate()}
          >
            {t("mark_all_read")}
          </Button>
        </div>
        {q.isPending ? (
          <div className="space-y-3 p-4">
            <Skeleton className="h-4 w-3/4" />
            <Skeleton className="h-4 w-1/2" />
          </div>
        ) : items.length === 0 ? (
          <Empty className="py-10">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <BellOff />
              </EmptyMedia>
              <EmptyTitle>{t("empty_title")}</EmptyTitle>
              <EmptyDescription>{t("empty_body")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <ScrollArea className="max-h-96">
            <NotificationList items={items} compact />
          </ScrollArea>
        )}
      </PopoverContent>
    </Popover>
  )
}
