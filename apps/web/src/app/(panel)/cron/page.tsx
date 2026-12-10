import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { CronView } from "./cron-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("cron") }
}

export default function Page() {
  // The view reads the selected account (and a job to show) from the URL.
  return (
    <Suspense>
      <CronView />
    </Suspense>
  )
}
