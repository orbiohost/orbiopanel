"use client"

import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import { Badge } from "@orbiopanel/ui/components/badge"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import { Checkbox } from "@orbiopanel/ui/components/checkbox"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Label } from "@orbiopanel/ui/components/label"
import { Textarea } from "@orbiopanel/ui/components/textarea"
import { useMutation } from "@tanstack/react-query"
import { Copy, ShieldCheck } from "lucide-react"
import { useTranslations } from "next-intl"
import { useId, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"

type Keys = { ds?: string[] | null; dnskey?: string[] | null; unavailable: boolean }

function KeyLine({ label, value, testId }: { label: string; value: string; testId: string }) {
  const t = useTranslations("dns")
  return (
    <div className="flex items-start gap-2">
      <code
        className="bg-muted min-w-0 flex-1 rounded-md px-2 py-1.5 font-mono text-xs break-all"
        data-testid={testId}
      >
        {value}
      </code>
      <Button
        variant="outline"
        size="sm"
        aria-label={t("copy", { what: label })}
        onClick={() => void navigator.clipboard.writeText(value).then(() => toast.success(t("copied")))}
      >
        <Copy />
      </Button>
    </div>
  )
}

/** DNSSEC on or off for a zone, and the DS records for the registrar (PLAN P3-D3). */
export function DNSSECCard({
  zoneId,
  zoneName,
  enabled,
  keys,
  readOnly,
  onChanged,
}: {
  zoneId: string
  zoneName: string
  enabled: boolean
  keys?: Keys | null
  readOnly: boolean
  onChanged: () => void
}) {
  const t = useTranslations("dns")
  const errorMessage = useErrorMessage()
  const [confirmOff, setConfirmOff] = useState(false)
  const set = useMutation({
    mutationFn: (on: boolean) =>
      call(
        api.PUT("/api/v1/dns/zones/{id}/dnssec", { params: { path: { id: zoneId } }, body: { enabled: on } }),
      ),
    onSuccess: (_, on) => {
      toast.success(on ? t("dnssec_turned_on") : t("dnssec_turned_off"))
      setConfirmOff(false)
      onChanged()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <h2>{t("dnssec_title")}</h2>
          {enabled ? (
            <Badge variant="secondary" data-testid="dnssec-on">
              <ShieldCheck /> {t("dnssec_signed")}
            </Badge>
          ) : null}
        </CardTitle>
        <CardDescription>{enabled ? t("dnssec_on_desc") : t("dnssec_off_desc")}</CardDescription>
        <CardAction>
          {enabled ? (
            <Button
              variant="outline"
              disabled={readOnly || set.isPending}
              onClick={() => setConfirmOff(true)}
            >
              {t("dnssec_turn_off")}
            </Button>
          ) : (
            <Button disabled={readOnly || set.isPending} onClick={() => set.mutate(true)}>
              {t("dnssec_turn_on")}
            </Button>
          )}
        </CardAction>
      </CardHeader>
      {enabled && keys ? (
        <CardContent className="space-y-3">
          {keys.unavailable ? (
            <Alert>
              <AlertTitle>{t("dnssec_keys_unavailable")}</AlertTitle>
            </Alert>
          ) : (
            <>
              <p className="text-muted-foreground text-xs font-medium">{t("dnssec_ds")}</p>
              {(keys.ds ?? []).map((ds) => (
                <KeyLine key={ds} label={t("dnssec_ds")} value={ds} testId="dnssec-ds" />
              ))}
              <details>
                <summary className="text-muted-foreground cursor-pointer text-xs font-medium">
                  {t("dnssec_dnskey")}
                </summary>
                <div className="mt-2 space-y-2">
                  {(keys.dnskey ?? []).map((k) => (
                    <KeyLine key={k} label={t("dnssec_dnskey")} value={k} testId="dnssec-dnskey" />
                  ))}
                </div>
              </details>
            </>
          )}
        </CardContent>
      ) : null}
      <ConfirmDestructive
        open={confirmOff}
        onOpenChange={setConfirmOff}
        title={t("dnssec_off_title")}
        description={t("dnssec_off_confirm", { zone: zoneName })}
        confirmText={zoneName}
        actionLabel={t("dnssec_turn_off")}
        onConfirm={() => set.mutate(false)}
      />
    </Card>
  )
}

type Problem = { line: number; code: string }
type Plan = {
  added: number
  removed: number
  total: number
  errors?: Problem[] | null
  skipped?: Problem[] | null
}

/** Paste a BIND zone file, preview what it changes, then import it. */
export function ImportZoneDialog({
  zoneId,
  zoneName,
  onClose,
  onImported,
}: {
  zoneId: string
  zoneName: string
  onClose: () => void
  onImported: () => void
}) {
  const t = useTranslations("dns")
  const tc = useTranslations("common")
  const te = useTranslations("errors")
  const errorMessage = useErrorMessage()
  const textId = useId()
  const replaceId = useId()
  const [text, setText] = useState("")
  const [replace, setReplace] = useState(false)
  const [plan, setPlan] = useState<{ plan: Plan; text: string; replace: boolean } | null>(null)
  const send = (dryRun: boolean) =>
    call(
      api.POST("/api/v1/dns/zones/{id}/import", {
        params: { path: { id: zoneId } },
        body: { text, replace, dry_run: dryRun },
      }),
    )
  const preview = useMutation({
    mutationFn: () => send(true),
    onSuccess: (p) => setPlan({ plan: p, text, replace }),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const run = useMutation({
    mutationFn: () => send(false),
    onSuccess: (r) => {
      toast.success(t("import_done", { added: r.added, removed: r.removed }))
      onClose()
      onImported()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const current = plan?.text === text && plan.replace === replace ? plan.plan : null
  const errors = current?.errors ?? []
  const problem = (p: Problem) => {
    const key = p.code as Parameters<typeof te>[0]
    const msg = te.has(key) ? te(key) : te("generic")
    return p.line > 0 ? t("import_line", { line: p.line, message: msg }) : msg
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("import_title")}</DialogTitle>
          <DialogDescription>{t("import_desc", { zone: zoneName })}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor={textId}>{t("import_text")}</Label>
            <Textarea
              id={textId}
              value={text}
              onChange={(e) => setText(e.target.value)}
              rows={12}
              spellCheck={false}
              className="font-mono text-xs"
              placeholder={"$TTL 3600\n@   IN A     203.0.113.7\nwww IN CNAME @\n@   IN MX 10 mail"}
            />
          </div>
          <div className="flex items-start gap-2">
            <Checkbox id={replaceId} checked={replace} onCheckedChange={(v) => setReplace(v === true)} />
            <div className="grid gap-1">
              <Label htmlFor={replaceId}>{t("import_replace")}</Label>
              <p className="text-muted-foreground text-sm">{t("import_replace_help")}</p>
            </div>
          </div>
          {current ? (
            <div className="space-y-3" data-testid="import-preview">
              <p className="text-sm">
                {t("import_summary", {
                  added: current.added,
                  removed: current.removed,
                  total: current.total,
                })}
              </p>
              {errors.length ? (
                <Alert variant="destructive">
                  <AlertTitle>{t("import_errors")}</AlertTitle>
                  <AlertDescription>
                    <ul className="list-disc pl-4">
                      {errors.slice(0, 20).map((p, i) => (
                        <li key={i}>{problem(p)}</li>
                      ))}
                    </ul>
                  </AlertDescription>
                </Alert>
              ) : null}
              {current.skipped?.length ? (
                <details>
                  <summary className="text-muted-foreground cursor-pointer text-sm">
                    {t("import_skipped", { count: current.skipped.length })}
                  </summary>
                  <ul className="text-muted-foreground mt-2 list-disc pl-4 text-sm">
                    {current.skipped.slice(0, 50).map((p, i) => (
                      <li key={i}>{problem(p)}</li>
                    ))}
                  </ul>
                </details>
              ) : null}
            </div>
          ) : null}
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            {tc("cancel")}
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={!text.trim() || preview.isPending}
            onClick={() => preview.mutate()}
          >
            {t("import_preview")}
          </Button>
          <Button
            type="button"
            variant={replace && current && current.removed > 0 ? "destructive" : "default"}
            disabled={
              !current || errors.length > 0 || run.isPending || (current.added === 0 && current.removed === 0)
            }
            onClick={() => run.mutate()}
          >
            {t("import_run")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
