import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { WordPressView } from "./wordpress-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("wordpress") }
}

export default function Page() {
  // The view reads the selected site from the URL (useSearchParams).
  return (
    <Suspense>
      <WordPressView />
    </Suspense>
  )
}
