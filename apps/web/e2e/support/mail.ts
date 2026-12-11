import { execFileSync } from "node:child_process"
import https from "node:https"
import net from "node:net"
import tls from "node:tls"

// Just enough SMTP and IMAP to check the dev mail server (the `mail`
// container, 127.0.0.1 only, with a self-signed certificate).

const HOST = "127.0.0.1"
export const MAIL_HOST = "mail.orbiopanel.test"

class Lines {
  private buf = ""
  private error: Error | undefined
  private waiting: (() => void) | undefined
  constructor(private readonly sock: net.Socket) {
    sock.setEncoding("utf8")
    sock.setTimeout(20_000, () => sock.destroy(new Error("mail server timeout")))
    sock.on("data", (d: string) => {
      this.buf += d
      this.waiting?.()
    })
    sock.on("error", (e) => {
      this.error = e
      this.waiting?.()
    })
    sock.on("close", () => {
      this.error ??= new Error("connection closed")
      this.waiting?.()
    })
  }
  send(s: string) {
    this.sock.write(`${s}\r\n`)
  }
  /** Reads up to and including the first match of `re`. */
  async until(re: RegExp): Promise<string> {
    for (;;) {
      const m = re.exec(this.buf)
      if (m) {
        const end = m.index + m[0].length
        const out = this.buf.slice(0, end)
        this.buf = this.buf.slice(end)
        return out
      }
      if (this.error) throw this.error
      await new Promise<void>((r) => (this.waiting = r))
    }
  }
  close() {
    this.sock.destroy()
  }
}

const secure = (port: number) =>
  new Lines(tls.connect({ host: HOST, port, servername: MAIL_HOST, rejectUnauthorized: false }))

// The last line of an SMTP reply: "250 text" ("250-text" goes on).
const SMTP_REPLY = /^\d{3} .*\r\n/m

async function smtp(l: Lines, cmd: string): Promise<string> {
  l.send(cmd)
  return (await l.until(SMTP_REPLY)).trim()
}

/** Signs in on port 465 and sends one message; returns the last reply. */
export async function sendMail(m: {
  user: string
  password: string
  from?: string
  to: string
  subject: string
}): Promise<string> {
  const l = secure(2465)
  try {
    await l.until(SMTP_REPLY)
    await smtp(l, "EHLO e2e.test")
    const auth = Buffer.from(`\0${m.user}\0${m.password}`).toString("base64")
    for (const cmd of [`AUTH PLAIN ${auth}`, `MAIL FROM:<${m.from ?? m.user}>`, `RCPT TO:<${m.to}>`]) {
      const r = await smtp(l, cmd)
      if (!r.startsWith("2")) return r
    }
    await smtp(l, "DATA")
    return await smtp(
      l,
      [
        `From: <${m.from ?? m.user}>`,
        `To: <${m.to}>`,
        `Subject: ${m.subject}`,
        `Date: ${new Date().toUTCString()}`,
        `Message-ID: <${Date.now()}.${Math.random().toString(36).slice(2)}@e2e.test>`,
        "",
        "Hello from the end-to-end test.",
        ".",
      ].join("\r\n"),
    )
  } finally {
    l.close()
  }
}

/** Asks port 25, as another mail server would, whether `to` is accepted. */
export async function rcptReply(to: string): Promise<string> {
  const l = new Lines(net.connect(2525, HOST))
  try {
    await l.until(SMTP_REPLY)
    await smtp(l, "EHLO sender.test")
    await smtp(l, "MAIL FROM:<someone@sender.test>")
    return await smtp(l, `RCPT TO:<${to}>`)
  } finally {
    l.close()
  }
}

/** Signs in over IMAP and returns a folder's headers, or null if refused. */
export async function inbox(user: string, password: string, folder = "INBOX"): Promise<string | null> {
  const l = secure(2993)
  try {
    await l.until(/^\* OK.*\r\n/m)
    const quoted = password.replace(/["\\]/g, "\\$&")
    l.send(`a1 LOGIN "${user}" "${quoted}"`)
    if (!/^a1 OK/m.test(await l.until(/^a1 .*\r\n/m))) return null
    l.send(`a2 SELECT "${folder}"`)
    await l.until(/^a2 .*\r\n/m)
    l.send("a3 FETCH 1:* (BODY.PEEK[HEADER])")
    return await l.until(/^a3 .*\r\n/m)
  } finally {
    l.close()
  }
}

/** The folders a mail program shows (the ones subscribed to). */
export async function subscribedFolders(user: string, password: string): Promise<string> {
  const l = secure(2993)
  try {
    await l.until(/^\* OK.*\r\n/m)
    l.send(`a1 LOGIN "${user}" "${password.replace(/["\\]/g, "\\$&")}"`)
    await l.until(/^a1 .*\r\n/m)
    l.send('a2 LSUB "" "*"')
    return await l.until(/^a2 .*\r\n/m)
  } finally {
    l.close()
  }
}

/** How many of a domain's addresses the webmail keeps data of. */
export function webmailUsers(domain: string): number {
  const php = `$db = new PDO("sqlite:/var/roundcube/db/roundcube.db");
    $q = $db->prepare("SELECT count(*) FROM users WHERE username LIKE ?");
    $q->execute(["%@" . $argv[1]]); echo $q->fetchColumn();`
  return Number(
    execFileSync("docker", ["exec", "orbiopanel-dev-webmail-1", "php", "-r", php, domain], {
      encoding: "utf8",
    }),
  )
}

/** The front page of `host`, from the dev Caddy over HTTPS. */
export function throughCaddy(host: string): Promise<{ status: number; body: string; cookies: string[] }> {
  return new Promise((resolve, reject) => {
    https
      .get(
        {
          host: HOST,
          port: 8443,
          servername: host,
          headers: { Host: host },
          rejectUnauthorized: false,
          agent: false,
        },
        (res) => {
          let body = ""
          res.setEncoding("utf8")
          res.on("data", (d: string) => (body += d))
          res.on("end", () =>
            resolve({ status: res.statusCode ?? 0, body, cookies: res.headers["set-cookie"] ?? [] }),
          )
          res.on("error", reject)
        },
      )
      .on("error", reject)
  })
}
