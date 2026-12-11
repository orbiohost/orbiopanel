import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"

import { SecurityView } from "./security-view"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("security") }
}

export default function Page() {
  return <SecurityView />
}
