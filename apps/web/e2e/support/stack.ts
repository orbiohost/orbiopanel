import { execFileSync } from "node:child_process"
import { randomBytes } from "node:crypto"
import { existsSync } from "node:fs"
import net from "node:net"
import path from "node:path"

// Helpers that talk to the local dev stack started by `make dev`.
// `make e2e` sources deploy/dev/env.sh, so the ORBIO_* variables are set.
// Every external command uses an argument array, never a shell string.

export const repoRoot = path.resolve(import.meta.dirname, "../../../..")

export type TestUser = { email: string; password: string; name: string }

function requireEnv(name: string): string {
  const v = process.env[name]
  if (!v) throw new Error(`${name} is not set: run the tests with \`make e2e\``)
  return v
}

/** Creates an admin through the real CLI (there is no sign-up page). */
export function createAdmin(prefix = "e2e"): TestUser {
  requireEnv("ORBIO_DATABASE_URL")
  const user: TestUser = {
    email: `${prefix}-${randomBytes(5).toString("hex")}@example.com`,
    password: `e2e ${randomBytes(9).toString("base64url")} pass`,
    name: "E2E Admin",
  }
  const bin = path.join(
    repoRoot,
    "bin",
    process.platform === "win32" ? "orbiopanel-api.exe" : "orbiopanel-api",
  )
  const [cmd, args] = existsSync(bin)
    ? [bin, ["admin", "create", "--email", user.email, "--name", user.name]]
    : [
        "go",
        [
          "run",
          "./apps/api/cmd/orbiopanel-api",
          "admin",
          "create",
          "--email",
          user.email,
          "--name",
          user.name,
        ],
      ]
  execFileSync(cmd, args, {
    cwd: repoRoot,
    input: `${user.password}\n`,
    stdio: ["pipe", "ignore", "pipe"],
    timeout: 120_000,
  })
  return user
}

/** Sends one command to Redis over RESP and returns the raw reply. */
function redisCommands(url: URL, commands: string[][]): Promise<string> {
  const CRLF = "\r\n"
  const encode = (args: string[]) =>
    `*${String(args.length)}${CRLF}` +
    args.map((a) => `$${String(Buffer.byteLength(a))}${CRLF}${a}${CRLF}`).join("")
  return new Promise((resolve, reject) => {
    const sock = net.connect(Number(url.port || 6379), url.hostname)
    let reply = ""
    sock.setTimeout(10_000, () => sock.destroy(new Error("redis timeout")))
    sock.on("data", (d) => {
      reply += d.toString()
      // One reply line per command: +OK / :0 / -ERR ...
      if (reply.split(CRLF).filter(Boolean).length >= commands.length) sock.end()
    })
    sock.on("end", () => {
      resolve(reply)
    })
    sock.on("error", reject)
    sock.write(commands.map(encode).join(""))
  })
}

/**
 * All browser tests reach the API from 127.0.0.1, so they share the per-IP
 * limits (20 sign-ins a minute). Clear only the per-IP counters in the *dev*
 * Redis between tests; per-account limits and lockout stay in force.
 * Talks RESP directly so the password never appears on a command line.
 */
export async function resetIpRateLimits() {
  const url = new URL(requireEnv("ORBIO_REDIS_URL"))
  if (!["127.0.0.1", "localhost", "[::1]"].includes(url.hostname)) {
    throw new Error("refusing to clear rate limits on a non-local Redis")
  }
  const password = decodeURIComponent(url.password)
  const reply = await redisCommands(url, [
    ["AUTH", password],
    [
      "EVAL",
      "for _, k in ipairs(redis.call('KEYS', ARGV[1])) do redis.call('DEL', k) end return 0",
      "0",
      "rl:*_ip:*",
    ],
  ])
  const err = /^-(.*)$/m.exec(reply)
  if (err) throw new Error(`redis: ${err[1] ?? ""}`)
}

/** The dev S3 server (deploy/compose.dev.yaml), addressed the way the one-shot
 *  restic containers reach it: by its address on Docker's default bridge. */
export function devS3(): { endpoint: string; secret: string } {
  const ip = execFileSync(
    "docker",
    [
      "inspect",
      "orbiopanel-dev-s3-1",
      "--format",
      '{{(index .NetworkSettings.Networks "bridge").IPAddress}}',
    ],
    { encoding: "utf8" },
  ).trim()
  return { endpoint: `${ip}:7070`, secret: requireEnv("S3_DEV_SECRET") }
}

/** Files under a folder of the dev S3 server's storage. */
export function devS3Files(folder: string): string[] {
  return execFileSync(
    "docker",
    ["exec", "orbiopanel-dev-s3-1", "find", "/data", "-type", "f", "-path", `/data/${folder}/*`],
    { encoding: "utf8" },
  )
    .split("\n")
    .filter(Boolean)
}
