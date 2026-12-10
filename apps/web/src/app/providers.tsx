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

let nonceSet = false

/**
 * The nonce the page's CSP allows: the one on the document's own scripts.
 * Not the prop on later renders: each client-side navigation fetches the
 * page again and the server mints a new nonce for that response, but the
 * document keeps the CSP header of its first load.
 */
function setDocumentNonce(fallback: string | undefined) {
  if (nonceSet || typeof window === "undefined") return
  // Browsers hide the nonce attribute but keep the property.
  const n = document.querySelector<HTMLScriptElement>("script[nonce]")?.nonce ?? fallback
  if (!n) return
  setNonce(n)
  nonceSet = true
}

export function Providers({ nonce, children }: { nonce: string | undefined; children: React.ReactNode }) {
  const [client] = useState(makeClient)
  // Radix's scroll lock (react-remove-scroll), CodeMirror and xterm.js add
  // <style> tags; get-nonce is where they read the CSP nonce from.
  setDocumentNonce(nonce)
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
