import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"

import { AppDetailView } from "./app-detail"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("nav"))("apps") }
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
  // A deploy job to show with its live log (from a notification link).
  const jobId = typeof job === "string" && /^[0-9a-f-]{36}$/.test(job) ? job : undefined
  return <AppDetailView id={id} initialJob={jobId} />
}
