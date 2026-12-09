"use client"

import type { paths } from "@orbiopanel/types"
import createClient from "openapi-fetch"

// Browser API client. Same origin only: requests go to /api on the panel's
// own host, cookies ride along automatically (HttpOnly, never readable
// here), and every state-changing request carries the CSRF token.

let csrfToken: string | null = null
let inflight: Promise<string> | null = null

/** Store a token the API returned (login, MFA and logout rotate it). */
export function setCsrfToken(token: string) {
  csrfToken = token
}

function fetchCsrf(): Promise<string> {
  inflight ??= fetch("/api/v1/auth/csrf", { credentials: "same-origin", cache: "no-store" })
    .then(async (r) => {
      if (!r.ok) throw new Error(`csrf ${r.status}`)
      const body = (await r.json()) as { csrf_token: string }
      csrfToken = body.csrf_token
      return body.csrf_token
    })
    .finally(() => {
      inflight = null
    })
  return inflight
}

function withToken(req: Request, token: string): Request {
  const headers = new Headers(req.headers)
  headers.set("X-CSRF-Token", token)
  return new Request(req, { headers })
}

async function isCsrfFailure(res: Response): Promise<boolean> {
  if (res.status !== 403) return false
  try {
    const body = (await res.clone().json()) as { detail?: string }
    return body.detail === "csrf_failed"
  } catch {
    return false
  }
}

const SAFE = new Set(["GET", "HEAD"])

/**
 * Adds the CSRF header to unsafe requests. A token is bound to the session,
 * so after the session changes (login, another tab signing out) the first
 * attempt can fail with csrf_failed: fetch a fresh token and retry once.
 */
export async function csrfFetch(req: Request): Promise<Response> {
  if (SAFE.has(req.method)) return fetch(req)
  const backup = req.clone()
  const res = await fetch(withToken(req, csrfToken ?? (await fetchCsrf())))
  if (await isCsrfFailure(res)) {
    csrfToken = null
    return fetch(withToken(backup, await fetchCsrf()))
  }
  return res
}

export const api = createClient<paths>({
  baseUrl: "",
  credentials: "same-origin",
  cache: "no-store",
  fetch: csrfFetch,
})
