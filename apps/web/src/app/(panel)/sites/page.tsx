import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"

import { SitesList } from "./sites-list"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("sites") }
}

export default function Page() {
  return <SitesList />
}
