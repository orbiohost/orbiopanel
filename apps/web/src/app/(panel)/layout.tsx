import { cookies } from "next/headers"
import { redirect } from "next/navigation"

import { PanelShell } from "@/components/panel/panel-shell"
import { serverApi } from "@/lib/api/server"

// Every panel page renders inside this layout, which checks the session with
// the API on each request. The proxy's cookie check is only a shortcut; this
// is the real gate on the web side (and the API checks every call again).
export default async function PanelLayout({ children }: { children: React.ReactNode }) {
  const client = await serverApi()
  let result
  try {
    result = await client.GET("/api/v1/me")
  } catch {
    throw new Error("The API is not reachable.")
  }
  if (result.response.status === 401) redirect("/login")
  if (!result.data) throw new Error(`The API answered ${result.response.status}.`)
  const sidebarOpen = (await cookies()).get("sidebar_state")?.value !== "false"
  return (
    <PanelShell me={result.data} sidebarOpen={sidebarOpen}>
      {children}
    </PanelShell>
  )
}
