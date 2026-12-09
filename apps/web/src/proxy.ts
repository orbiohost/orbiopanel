import { NextResponse, type NextRequest } from "next/server"

import { buildCsp, isPublicPath, safeNextPath, SESSION_COOKIE } from "@/lib/security"

// Runs before every page request: sets a per-request CSP nonce and sends
// visitors without a session cookie to the login page. The cookie check is
// only a fast path for UX; the API validates the session on every call and
// the panel layout re-checks it server-side.
export function proxy(request: NextRequest) {
  const nonce = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(18))))
  const csp = buildCsp(nonce, process.env.NODE_ENV === "development")
  const { pathname, search } = request.nextUrl

  if (!isPublicPath(pathname) && !request.cookies.has(SESSION_COOKIE)) {
    const url = request.nextUrl.clone()
    url.pathname = "/login"
    url.search = ""
    const next = safeNextPath(pathname + search)
    if (next !== "/dashboard" && next !== "/") url.searchParams.set("next", next)
    const res = NextResponse.redirect(url)
    res.headers.set("Content-Security-Policy", csp)
    return res
  }

  const headers = new Headers(request.headers)
  headers.set("x-nonce", nonce)
  headers.set("Content-Security-Policy", csp)
  const res = NextResponse.next({ request: { headers } })
  res.headers.set("Content-Security-Policy", csp)
  res.headers.set("Cache-Control", "private, no-store")
  return res
}

export const config = {
  matcher: [
    {
      source: "/((?!api/|ws/|_next/static|_next/image|favicon.ico|icon.svg).*)",
      missing: [
        { type: "header", key: "next-router-prefetch" },
        { type: "header", key: "purpose", value: "prefetch" },
      ],
    },
  ],
}
