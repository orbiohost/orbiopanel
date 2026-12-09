import { Button } from "@orbiopanel/ui/components/button"
import Link from "next/link"
import { getTranslations } from "next-intl/server"

export default async function NotFound() {
  const t = await getTranslations("not_found")
  return (
    <main className="flex min-h-svh flex-col items-center justify-center gap-4 p-6 text-center">
      <p className="text-muted-foreground font-mono text-sm">404</p>
      <h1 className="text-2xl font-semibold tracking-tight">{t("title")}</h1>
      <p className="text-muted-foreground max-w-sm text-sm">{t("body")}</p>
      <Button asChild>
        <Link href="/dashboard">{t("home")}</Link>
      </Button>
    </main>
  )
}
