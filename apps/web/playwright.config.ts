import { defineConfig, devices } from "@playwright/test"

// E2E runs against the full dev stack (`make dev`): dev proxy on :8080 in
// front of the Go API and Next. The stack must already be running; the
// tests create their own users through `orbiopanel-api admin create`.
const baseURL = process.env.E2E_BASE_URL ?? "http://localhost:8080"

export default defineConfig({
  testDir: "./e2e",
  fullyParallel: false,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  workers: 1,
  reporter: process.env.CI ? [["github"], ["html", { open: "never" }]] : "list",
  use: {
    baseURL,
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
})
