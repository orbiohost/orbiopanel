import { getTranslations } from "next-intl/server"

import { PageHeader } from "@/components/page-header"

import { SettingsNav } from "./settings-nav"

export default async function SettingsLayout({ children }: { children: React.ReactNode }) {
  const t = await getTranslations("settings")
  return (
    <>
      <PageHeader title={t("title")} description={t("subtitle")} />
      <div className="grid gap-8 lg:grid-cols-[13rem_1fr]">
        <SettingsNav />
        <div className="min-w-0 space-y-6">{children}</div>
      </div>
    </>
  )
}
