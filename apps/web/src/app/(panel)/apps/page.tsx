import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { AppsView } from "./apps-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("apps") }
}

export default function Page() {
  // The view reads the selected account from the URL.
  return (
    <Suspense>
      <AppsView />
    </Suspense>
  )
}
