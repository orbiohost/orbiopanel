import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"
import { Suspense } from "react"

import { FileManager } from "./file-manager"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("files") }
}

export default function Page() {
  // The file manager reads its folder from the URL (useSearchParams).
  return (
    <Suspense>
      <FileManager />
    </Suspense>
  )
}
