import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { MfaChallenge } from "./mfa-challenge"

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("mfa")
  return { title: t("title") }
}

export default function MfaPage() {
  return (
    <Suspense>
      <MfaChallenge />
    </Suspense>
  )
}
