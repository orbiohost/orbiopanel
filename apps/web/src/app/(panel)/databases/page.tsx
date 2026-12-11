import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { DatabasesView } from "./databases-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("databases") }
}

export default function Page() {
  // The view reads the selected account from the URL (useSearchParams).
  return (
    <Suspense>
      <DatabasesView />
    </Suspense>
  )
}
