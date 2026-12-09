import path from "node:path"

import type { NextConfig } from "next"
import createNextIntlPlugin from "next-intl/plugin"

const withNextIntl = createNextIntlPlugin("./src/i18n/request.ts")

// Security headers that do not depend on the request live here. The CSP
// needs a fresh nonce per request, so src/proxy.ts sets it.
const staticHeaders = [
  { key: "X-Content-Type-Options", value: "nosniff" },
  { key: "X-Frame-Options", value: "DENY" },
  { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
  { key: "Cross-Origin-Opener-Policy", value: "same-origin" },
  { key: "Cross-Origin-Resource-Policy", value: "same-origin" },
  {
    key: "Permissions-Policy",
    value:
      "accelerometer=(), autoplay=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), " +
      "magnetometer=(), microphone=(), midi=(), payment=(), usb=(), " +
      "publickey-credentials-get=(self), publickey-credentials-create=(self), clipboard-write=(self)",
  },
  { key: "Strict-Transport-Security", value: "max-age=63072000; includeSubDomains; preload" },
]

const config: NextConfig = {
  reactStrictMode: true,
  // A self-contained server for production (deploy/systemd/orbiopanel-web.service).
  output: "standalone",
  outputFileTracingRoot: path.join(import.meta.dirname, "../.."),
  poweredByHeader: false,
  // Workspace packages ship TypeScript source.
  transpilePackages: ["@orbiopanel/ui", "@orbiopanel/types"],
  typedRoutes: true,
  productionBrowserSourceMaps: false,
  headers() {
    return Promise.resolve([{ source: "/:path*", headers: staticHeaders }])
  },
}

export default withNextIntl(config)
