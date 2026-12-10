import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { DNSView } from "./dns-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("dns") }
}

export default function Page() {
  // The view reads the selected account and zone from the URL.
  return (
    <Suspense>
      <DNSView />
    </Suspense>
  )
}
