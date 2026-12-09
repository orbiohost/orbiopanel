import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ApiError, call, toApiError } from "./errors"

type Seen = { url: string; method: string; csrf: string | null; body: string }

function setup(responses: ((req: Request) => Response)[]) {
  const seen: Seen[] = []
  let i = 0
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      // The client uses relative URLs, as a browser would; resolve them like one.
      const req = input instanceof Request ? input : new Request(new URL(String(input), "http://localhost"))
      seen.push({
        url: new URL(req.url).pathname,
        method: req.method,
        csrf: req.headers.get("X-CSRF-Token"),
        body: await req.clone().text(),
      })
      const respond = responses[i++]
      if (!respond) throw new Error(`unexpected request ${req.method} ${req.url}`)
      return respond(req)
    }),
  )
  return seen
}

const json = (status: number, body: unknown) => () =>
  status === 204
    ? new Response(null, { status })
    : new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } })

describe("csrfFetch", () => {
  beforeEach(() => {
    vi.resetModules()
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it("does not add a token to GET requests", async () => {
    const seen = setup([json(200, { ok: true })])
    const { csrfFetch } = await import("./client")
    await csrfFetch(new Request("http://localhost/api/v1/me"))
    expect(seen).toEqual([{ url: "/api/v1/me", method: "GET", csrf: null, body: "" }])
  })

  it("fetches a token once and sends it on unsafe requests", async () => {
    const seen = setup([json(200, { csrf_token: "t1" }), json(204, {}), json(204, {})])
    const { csrfFetch } = await import("./client")
    await csrfFetch(new Request("http://localhost/api/v1/a", { method: "POST", body: "{}" }))
    await csrfFetch(new Request("http://localhost/api/v1/b", { method: "DELETE" }))
    expect(seen.map((s) => [s.url, s.csrf])).toEqual([
      ["/api/v1/auth/csrf", null],
      ["/api/v1/a", "t1"],
      ["/api/v1/b", "t1"],
    ])
  })

  it("refreshes the token and retries once, with the same body, after csrf_failed", async () => {
    const seen = setup([
      json(200, { csrf_token: "old" }),
      json(403, { detail: "csrf_failed" }),
      json(200, { csrf_token: "new" }),
      json(200, { ok: true }),
    ])
    const { csrfFetch } = await import("./client")
    const res = await csrfFetch(new Request("http://localhost/api/v1/x", { method: "POST", body: '{"a":1}' }))
    expect(res.status).toBe(200)
    expect(seen.map((s) => [s.url, s.csrf, s.body])).toEqual([
      ["/api/v1/auth/csrf", null, ""],
      ["/api/v1/x", "old", '{"a":1}'],
      ["/api/v1/auth/csrf", null, ""],
      ["/api/v1/x", "new", '{"a":1}'],
    ])
  })

  it("does not retry other 403s, and never loops", async () => {
    const seen = setup([json(200, { csrf_token: "t" }), json(403, { detail: "forbidden" })])
    const { csrfFetch } = await import("./client")
    const res = await csrfFetch(new Request("http://localhost/api/v1/x", { method: "POST" }))
    expect(res.status).toBe(403)
    expect(seen).toHaveLength(2)
  })

  it("uses a token handed over by login", async () => {
    const seen = setup([json(204, {})])
    const { csrfFetch, setCsrfToken } = await import("./client")
    setCsrfToken("from-login")
    await csrfFetch(new Request("http://localhost/api/v1/x", { method: "PATCH" }))
    expect(seen[0]?.csrf).toBe("from-login")
  })
})

describe("API errors", () => {
  it("uses the problem detail as the code and reads Retry-After", () => {
    const e = toApiError(
      { detail: "rate_limited" },
      new Response(null, { status: 429, headers: { "Retry-After": "30" } }),
    )
    expect(e).toMatchObject({ status: 429, code: "rate_limited", retryAfter: 30 })
  })

  it("never exposes free-form server text as a code", () => {
    expect(
      toApiError({ detail: 'pq: relation "users" does not exist' }, new Response(null, { status: 500 })).code,
    ).toBe("request_failed")
    expect(
      toApiError({ detail: "expected string, got number" }, new Response(null, { status: 422 })).code,
    ).toBe("validation_failed")
    expect(toApiError("<html>", new Response(null, { status: 502 })).code).toBe("request_failed")
  })

  it("call() returns data or throws ApiError, including on network failure", async () => {
    await expect(
      call(Promise.resolve({ data: 1, response: new Response(null, { status: 200 }) })),
    ).resolves.toBe(1)
    await expect(
      call(
        Promise.resolve({ error: { detail: "not_found" }, response: new Response(null, { status: 404 }) }),
      ),
    ).rejects.toMatchObject({ code: "not_found" })
    await expect(call(Promise.reject(new TypeError("Failed to fetch")))).rejects.toBeInstanceOf(ApiError)
  })
})
