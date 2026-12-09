"use client"

import { Toaster } from "@orbiopanel/ui/components/sonner"
import { TooltipProvider } from "@orbiopanel/ui/components/tooltip"
import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { setNonce } from "get-nonce"
import { ThemeProvider } from "next-themes"
import { useState } from "react"

import { isApiError } from "@/lib/api/errors"
import { safeNextPath } from "@/lib/security"

// A 401 anywhere means the session ended (idle timeout, revoked elsewhere):
// go to the login page and come back here afterwards.
function onUnauthorized(e: unknown) {
  if (isApiError(e) && e.status === 401 && e.code === "unauthorized") {
    const next = safeNextPath(window.location.pathname + window.location.search)
    // A full load on purpose: drops every cached query of the ended session.
    // eslint-disable-next-line @next/next/no-location-assign-relative-destination
    window.location.assign(`/login?next=${encodeURIComponent(next)}`)
  }
}

function makeClient() {
  return new QueryClient({
    queryCache: new QueryCache({ onError: onUnauthorized }),
    mutationCache: new MutationCache({ onError: onUnauthorized }),
    defaultOptions: {
      queries: {
        staleTime: 30_000,
        refetchOnWindowFocus: true,
        retry: (count, e) => !(isApiError(e) && e.status >= 400 && e.status < 500) && count < 2,
      },
      mutations: { retry: false },
    },
  })
}

export function Providers({ nonce, children }: { nonce: string | undefined; children: React.ReactNode }) {
  const [client] = useState(makeClient)
  // Radix's scroll lock (react-remove-scroll) injects <style> tags when a menu
  // or dialog opens; get-nonce is where it reads the CSP nonce from.
  if (typeof window !== "undefined" && nonce) setNonce(nonce)
  return (
    <ThemeProvider
      attribute="class"
      defaultTheme="system"
      enableSystem
      disableTransitionOnChange
      nonce={nonce}
    >
      <QueryClientProvider client={client}>
        <TooltipProvider delayDuration={300}>
          {children}
          <Toaster position="bottom-right" closeButton />
        </TooltipProvider>
      </QueryClientProvider>
    </ThemeProvider>
  )
}
