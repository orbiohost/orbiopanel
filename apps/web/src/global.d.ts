import type en from "../messages/en.json"

import type { Locale } from "./i18n/config"

declare module "next-intl" {
  // Module augmentation needs an interface.
  // eslint-disable-next-line @typescript-eslint/consistent-type-definitions
  interface AppConfig {
    Locale: Locale
    Messages: typeof en
  }
}
