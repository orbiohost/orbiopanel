// Pure helpers shared by the proxy and the UI. No secrets live here.

export const SESSION_COOKIE = "__Host-orbio_session"
export const LOCALE_COOKIE = "orbio_locale"

const PUBLIC_PATHS = ["/login", "/login/2fa", "/forgot-password", "/reset-password"]

export function isPublicPath(pathname: string): boolean {
  return PUBLIC_PATHS.includes(pathname)
}

/**
 * Returns a same-origin path to continue to after login, or /dashboard.
 * Rejects absolute URLs, protocol-relative URLs (//evil.com), backslash
 * tricks (/\evil.com) and control characters, so `next` can never become an
 * open redirect.
 */
export function safeNextPath(raw: string | null | undefined): string {
  if (!raw || raw.length > 512) return "/dashboard"
  if (!raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return "/dashboard"
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f\\]/.test(raw)) return "/dashboard"
  if (isPublicPath(raw.split(/[?#]/)[0] ?? "")) return "/dashboard"
  try {
    const u = new URL(raw, "http://x.invalid")
    if (u.origin !== "http://x.invalid") return "/dashboard"
    // Re-check after normalisation: "/..//evil" becomes "//evil", which a
    // browser would treat as a link to another host.
    const out = u.pathname + u.search
    if (out.startsWith("//") || isPublicPath(u.pathname)) return "/dashboard"
    return out
  } catch {
    return "/dashboard"
  }
}

/**
 * Sonner (toasts) inserts one fixed <style> element at runtime, without a
 * nonce. Allowing exactly that text by hash keeps the CSP strict. The unit
 * test recomputes it from the installed package, so an upgrade that changes
 * the CSS fails the build instead of silently unstyling toasts.
 */
export const SONNER_STYLE_HASH = "'sha256-StEaX+se6YS7pqjzrzMIA0KaX9zF/8zAhvQXZAe5epY='"

/**
 * Sonner appends its <style> empty and fills it in afterwards, so the browser
 * checks an empty stylesheet first. This is the hash of the empty string: it
 * allows a stylesheet with no rules, which can do nothing.
 */
export const EMPTY_STYLE_HASH = "'sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU='"

/**
 * Radix Select renders one fixed <style> element in its list (hiding the
 * scrollbar), without a nonce. Allowed by hash like Sonner's; the unit test
 * recomputes it from the installed package.
 */
export const RADIX_SELECT_STYLE_HASH = "'sha256-441zG27rExd4/il+NvIqyL8zFx5XmyNQtE381kSkUJk='"

/**
 * The page CSP. Scripts need the per-request nonce ('strict-dynamic' lets
 * Next's nonced bootstrap load its chunks). Style elements need the nonce in
 * production; style *attributes* are allowed because React and Radix set
 * positioning inline and attributes cannot run script.
 */
export function buildCsp(nonce: string, dev: boolean): string {
  const directives = [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${dev ? " 'unsafe-eval'" : ""}`,
    // Dev mode injects style tags without a nonce for hot reload.
    // (A hash or nonce would switch 'unsafe-inline' off, so dev gets neither.)
    dev
      ? "style-src-elem 'self' 'unsafe-inline'"
      : `style-src-elem 'self' 'nonce-${nonce}' ${SONNER_STYLE_HASH} ${RADIX_SELECT_STYLE_HASH} ${EMPTY_STYLE_HASH}`,
    "style-src-attr 'unsafe-inline'",
    "img-src 'self' data: blob:",
    "font-src 'self'",
    "connect-src 'self'",
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    "frame-src 'none'",
    "frame-ancestors 'none'",
    "manifest-src 'self'",
    "worker-src 'self'",
  ]
  if (!dev) directives.push("upgrade-insecure-requests")
  return directives.join("; ")
}
