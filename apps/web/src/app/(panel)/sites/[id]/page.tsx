import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"

import { SiteDetailView } from "./site-detail"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("sites") }
}

export default async function Page({
  params,
  searchParams,
}: {
  params: Promise<{ id: string }>
  searchParams: Promise<Record<string, string | string[] | undefined>>
}) {
  const { id } = await params
  const { job } = await searchParams
  // The job started by the create form, shown with its live log.
  const jobId = typeof job === "string" && /^[0-9a-f-]{36}$/.test(job) ? job : undefined
  return <SiteDetailView id={id} initialJob={jobId} />
}
