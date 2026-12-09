import "server-only"

import type { paths } from "@orbiopanel/types"
import { cookies, headers } from "next/headers"
import createClient from "openapi-fetch"

import { SESSION_COOKIE } from "@/lib/security"

// Server-side API client for Server Components. Talks to the API directly on
// loopback and forwards only the session cookie, the client IP and the user
// agent. Read-only: mutations always go through the browser client so they
// carry a CSRF token.
const baseUrl = process.env.ORBIO_API_INTERNAL_URL ?? "http://127.0.0.1:8081"

export async function serverApi() {
  const jar = await cookies()
  const h = await headers()
  const session = jar.get(SESSION_COOKIE)?.value
  const forward = new Headers()
  if (session) forward.set("Cookie", `${SESSION_COOKIE}=${session}`)
  // The edge proxy appends the real client address as the last entry.
  const xff = h.get("x-forwarded-for")?.split(",").at(-1)?.trim()
  if (xff) forward.set("X-Forwarded-For", xff)
  const ua = h.get("user-agent")
  if (ua) forward.set("User-Agent", ua.slice(0, 512))

  return createClient<paths>({
    baseUrl,
    cache: "no-store",
    fetch: (req: Request) => {
      if (req.method !== "GET") throw new Error("serverApi is read-only")
      const merged = new Headers(req.headers)
      forward.forEach((v, k) => merged.set(k, v))
      return fetch(new Request(req, { headers: merged }))
    },
  })
}
