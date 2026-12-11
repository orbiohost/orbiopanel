import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { EmailView } from "./email-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("email") }
}

export default function Page() {
  // The view reads the selected account and domain from the URL.
  return (
    <Suspense>
      <EmailView />
    </Suspense>
  )
}
