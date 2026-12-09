import type { Metadata } from "next"
import { getTranslations } from "next-intl/server"

import { BackupCodesCard } from "./backup-codes"
import { PasskeysCard } from "./passkeys"
import { PasswordCard } from "./password"
import { TotpCard } from "./totp"

export async function generateMetadata(): Promise<Metadata> {
  return { title: (await getTranslations("settings"))("security") }
}

export default function SecurityPage() {
  return (
    <>
      <PasswordCard />
      <TotpCard />
      <BackupCodesCard />
      <PasskeysCard />
    </>
  )
}
