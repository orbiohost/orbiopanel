import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { BackupsView } from "./backups-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("backups") }
}

export default function Page() {
  // The view reads the selected account from the URL.
  return (
    <Suspense>
      <BackupsView />
    </Suspense>
  )
}
