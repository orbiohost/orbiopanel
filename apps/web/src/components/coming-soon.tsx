import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { getTranslations } from "next-intl/server"

import { PageHeader } from "@/components/page-header"
import { sections, type SectionKey } from "@/lib/nav"

/**
 * A real, reachable section that has no features yet. It says which phase
 * delivers it instead of showing invented data.
 */
export async function ComingSoon({ section }: { section: SectionKey }) {
  const t = await getTranslations("coming_soon")
  const tn = await getTranslations("nav")
  const td = await getTranslations("nav_description")
  const s = sections.find((x) => x.key === section)
  if (!s) return null
  return (
    <>
      <PageHeader title={tn(section)} description={td(section)} />
      <div className="bg-card rounded-xl border">
        <Empty className="py-20">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <s.icon />
            </EmptyMedia>
            <EmptyTitle>{t("title", { phase: s.phase })}</EmptyTitle>
            <EmptyDescription>{t("body")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      </div>
    </>
  )
}
