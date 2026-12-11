import { useTranslations } from "next-intl"

/** Text for an error a job stored: the agent's code in words when there is a
 *  message for it, else the stored text as it is. */
export function useStoredError() {
  const te = useTranslations("errors")
  return (error: string) => {
    const key = error as Parameters<typeof te>[0]
    return /^[a-z0-9_]+$/.test(error) && te.has(key) ? te(key) : error
  }
}
