/** A failed API call. `code` is the API's machine-readable error code (the problem `detail`). */
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly retryAfter: number | undefined
  readonly fields: { location?: string; message?: string }[]

  constructor(status: number, code: string, retryAfter?: number, fields: ApiError["fields"] = []) {
    super(code)
    this.name = "ApiError"
    this.status = status
    this.code = code
    this.retryAfter = retryAfter
    this.fields = fields
  }
}

type Problem = { detail?: string; title?: string; errors?: { location?: string; message?: string }[] | null }

function isProblem(v: unknown): v is Problem {
  return typeof v === "object" && v !== null
}

// Codes are short snake_case identifiers; anything else (e.g. Huma's own
// validation text) is reported as a generic validation error.
const CODE_RE = /^[a-z][a-z0-9_]{1,63}$/

export function toApiError(error: unknown, response: Response): ApiError {
  const retry = Number(response.headers.get("Retry-After"))
  const retryAfter = Number.isFinite(retry) && retry > 0 ? retry : undefined
  let code = response.status === 422 ? "validation_failed" : "request_failed"
  let fields: ApiError["fields"] = []
  if (isProblem(error)) {
    if (typeof error.detail === "string" && CODE_RE.test(error.detail)) code = error.detail
    fields = error.errors ?? []
  }
  return new ApiError(response.status, code, retryAfter, fields)
}

type Result<D> = { data?: D; error?: unknown; response: Response }

/** Turns an openapi-fetch result into its data, or throws ApiError. */
export async function call<D>(promise: Promise<Result<D>>): Promise<D> {
  let r: Result<D>
  try {
    r = await promise
  } catch {
    throw new ApiError(0, "network_error")
  }
  if (!r.response.ok) throw toApiError(r.error, r.response)
  return r.data as D
}

export function isApiError(e: unknown, code?: string): e is ApiError {
  return e instanceof ApiError && (code === undefined || e.code === code)
}
