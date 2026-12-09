// Reads mail caught by the dev Mailpit (http://127.0.0.1:8025).

const MAILPIT = process.env.E2E_MAILPIT_URL ?? "http://127.0.0.1:8025"

type Summary = { ID: string; To: { Address: string }[]; Subject: string }

export async function waitForMessageTo(
  address: string,
  timeoutMs = 20_000,
): Promise<{ text: string; subject: string }> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const res = await fetch(`${MAILPIT}/api/v1/search?query=${encodeURIComponent(`to:"${address}"`)}`)
    if (res.ok) {
      const body = (await res.json()) as { messages: Summary[] | null }
      const hit = body.messages?.[0]
      if (hit) {
        const msg = (await (await fetch(`${MAILPIT}/api/v1/message/${hit.ID}`)).json()) as {
          Text: string
          Subject: string
        }
        return { text: msg.Text, subject: msg.Subject }
      }
    }
    await new Promise((r) => setTimeout(r, 500))
  }
  throw new Error(`no mail to ${address} within ${timeoutMs} ms`)
}
