import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"

import { ComingSoon } from "@/components/coming-soon"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("backups") }
}

export default function Page() {
  return <ComingSoon section="backups" />
}
