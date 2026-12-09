import { api, csrfFetch } from "@/lib/api/client"
import { ApiError, call, toApiError } from "@/lib/api/errors"

export type UploadProgress = { sent: number; total: number }

type Options = {
  accountId: string
  path: string
  file: Blob
  overwrite: boolean
  onProgress?: (p: UploadProgress) => void
  signal?: AbortSignal
  /** Retries per chunk after a network failure. */
  retries?: number
}

const base = (accountId: string) => `/api/v1/accounts/${encodeURIComponent(accountId)}/files`

async function sendChunk(url: string, body: Blob, signal?: AbortSignal): Promise<number> {
  let res: Response
  try {
    res = await csrfFetch(
      new Request(url, {
        method: "PUT",
        body,
        headers: { "Content-Type": "application/octet-stream" },
        credentials: "same-origin",
        cache: "no-store",
        signal,
      }),
    )
  } catch {
    if (signal?.aborted) throw new ApiError(0, "upload_cancelled")
    throw new ApiError(0, "network_error")
  }
  let data: unknown = null
  try {
    data = await res.json()
  } catch {
    // no body
  }
  if (!res.ok) throw toApiError(data, res)
  return (data as { received: number }).received
}

/**
 * Uploads a file in chunks the API accepts, resuming from what the server
 * has after a failed chunk, then moves it into place. Returns nothing; the
 * caller refreshes the listing.
 */
export async function uploadFile({
  accountId,
  path,
  file,
  overwrite,
  onProgress,
  signal,
  retries = 3,
}: Options) {
  const created = await call(
    api.POST("/api/v1/accounts/{id}/files/uploads", {
      params: { path: { id: accountId } },
      body: { path, size: file.size, overwrite },
    }),
  )
  const id = created.upload_id
  const chunk = created.chunk_size
  const url = (offset: number) => `${base(accountId)}/uploads/${encodeURIComponent(id)}?offset=${offset}`
  try {
    let sent = 0
    let failures = 0
    onProgress?.({ sent, total: file.size })
    while (sent < file.size) {
      if (signal?.aborted) throw new ApiError(0, "upload_cancelled")
      try {
        sent = await sendChunk(url(sent), file.slice(sent, sent + chunk), signal)
        failures = 0
      } catch (e) {
        const retriable =
          e instanceof ApiError && (e.code === "network_error" || e.code === "upload_offset_mismatch")
        if (!retriable || ++failures > retries) throw e
        // Ask the server how much arrived and carry on from there.
        const st = await call(
          api.GET("/api/v1/accounts/{id}/files/uploads/{upload_id}", {
            params: { path: { id: accountId, upload_id: id } },
          }),
        )
        sent = st.received
      }
      onProgress?.({ sent, total: file.size })
    }
    return await call(
      api.POST("/api/v1/accounts/{id}/files/uploads/{upload_id}/complete", {
        params: { path: { id: accountId, upload_id: id } },
      }),
    )
  } catch (e) {
    // Best effort: the server also deletes abandoned uploads after a day.
    void api
      .DELETE("/api/v1/accounts/{id}/files/uploads/{upload_id}", {
        params: { path: { id: accountId, upload_id: id } },
      })
      .catch(() => undefined)
    throw e
  }
}

/** The download URL of a file (a same-origin GET; the session cookie rides along). */
export function downloadUrl(accountId: string, path: string): string {
  return `${base(accountId)}/download?path=${encodeURIComponent(path)}`
}
