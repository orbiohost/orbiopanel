import { execFileSync } from "node:child_process"
import https from "node:https"

// Helpers for the app deploy tests. The dev Caddy serves HTTPS on
// 127.0.0.1:8443 by SNI, with certificates from the dev Pebble CA, which is
// not trusted here.
const EDGE_HTTPS = 8443

export function fetchEdgeOnce(host: string): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = https.get(
      {
        host: "127.0.0.1",
        port: EDGE_HTTPS,
        path: "/",
        headers: { Host: host },
        servername: host,
        rejectUnauthorized: false,
        timeout: 10_000,
        agent: false,
      },
      (res) => {
        let body = ""
        res.on("data", (c: Buffer) => (body += c.toString()))
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body }))
      },
    )
    req.on("error", reject)
    req.on("timeout", () => req.destroy(new Error("timeout")))
  })
}

/** Asks the edge until check passes (2 minutes at most). */
export async function fetchEdge(host: string, check: (a: { status: number; body: string }) => boolean) {
  const until = Date.now() + 120_000
  for (;;) {
    const a = await fetchEdgeOnce(host).catch((e: unknown) => ({ status: 0, body: String(e) }))
    if (check(a)) return a
    if (Date.now() > until) throw new Error(`${host}: ${a.status} ${a.body.slice(0, 200)}`)
    await new Promise((r) => setTimeout(r, 1_000))
  }
}

/** The app's running containers (the dev agent and the tests share Docker). */
export function appContainers(appId: string): string[] {
  return execFileSync("docker", [
    "ps",
    "--filter",
    `label=org.orbiopanel.app=${appId}`,
    "--filter",
    "label=org.orbiopanel.kind=app",
    "--format",
    "{{.Names}}",
  ])
    .toString()
    .split("\n")
    .filter(Boolean)
}

export function containerEnv(name: string): string[] {
  return JSON.parse(
    execFileSync("docker", ["inspect", "-f", "{{json .Config.Env}}", name]).toString(),
  ) as string[]
}

/** The title of the image a container runs (containers carry its labels). */
export function containerImageTitle(name: string): string {
  return execFileSync("docker", [
    "inspect",
    "-f",
    '{{index .Config.Labels "org.opencontainers.image.title"}}',
    name,
  ])
    .toString()
    .trim()
}
