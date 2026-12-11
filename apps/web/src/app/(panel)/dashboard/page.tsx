import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { Dashboard } from "./dashboard"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("dashboard") }
}

export default function DashboardPage() {
  // The account usage card reads the selected account from the URL.
  return (
    <Suspense>
      <Dashboard />
    </Suspense>
  )
}
