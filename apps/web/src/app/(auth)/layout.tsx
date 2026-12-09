import { getTranslations } from "next-intl/server"

import { Brand } from "@/components/brand"
import { LanguageSwitch } from "@/components/language-switch"
import { ThemeToggle } from "@/components/theme-toggle"

export default async function AuthLayout({ children }: { children: React.ReactNode }) {
  const t = await getTranslations("app")
  return (
    <div className="bg-muted/40 flex min-h-svh flex-col">
      <header className="flex items-center justify-between px-6 py-5">
        <Brand />
        <div className="flex items-center gap-1">
          <LanguageSwitch />
          <ThemeToggle />
        </div>
      </header>
      <main className="flex flex-1 items-start justify-center px-4 pt-[8vh] pb-16">
        <div className="w-full max-w-sm">{children}</div>
      </main>
      <footer className="text-muted-foreground px-6 py-4 text-center text-xs">{t("tagline")}</footer>
    </div>
  )
}
