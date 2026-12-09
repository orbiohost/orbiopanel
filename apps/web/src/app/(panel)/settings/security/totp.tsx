"use client"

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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { Smartphone } from "lucide-react"
import { useTranslations } from "next-intl"
import QRCode from "qrcode"
import { useEffect, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { OtpInput } from "@/components/otp-input"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys, useMeData } from "@/lib/queries"

import { BackupCodesDialog } from "./backup-codes"

type Setup = { otpauth_uri: string; secret: string }

/** Groups the base32 secret in fours so it can be typed by hand. */
export function groupSecret(s: string): string {
  return s.replace(/(.{4})/g, "$1 ").trim()
}

function SetupDialog({
  setup,
  onClose,
  onEnabled,
}: {
  setup: Setup | null
  onClose: () => void
  onEnabled: (codes: string[]) => void
}) {
  const t = useTranslations("security.totp")
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const [qr, setQr] = useState<string | null>(null)
  const [code, setCode] = useState("")

  useEffect(() => {
    if (!setup) return
    let live = true
    // Rendered locally: the secret never leaves the browser for a QR service.
    void QRCode.toDataURL(setup.otpauth_uri, { margin: 1, width: 200, errorCorrectionLevel: "M" }).then(
      (url) => {
        if (live) setQr(url)
      },
    )
    return () => {
      live = false
      setQr(null)
      setCode("")
    }
  }, [setup])

  const confirm = useMutation({
    mutationFn: (c: string) =>
      withReauth(() => call(api.POST("/api/v1/me/totp/confirm", { body: { code: c } }))),
    onSuccess: (r) => onEnabled(r.codes ?? []),
    onError: () => setCode(""),
  })

  return (
    <Dialog open={setup !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("setup_title")}</DialogTitle>
          <DialogDescription>{t("setup_body")}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col items-center gap-4">
          <div className="size-[200px] rounded-lg bg-white p-2">
            {/* eslint-disable-next-line @next/next/no-img-element -- data: URL generated in the browser */}
            {qr ? <img src={qr} alt={t("qr_alt")} width={184} height={184} /> : null}
          </div>
          <div className="text-center">
            <p className="text-muted-foreground text-xs">{t("manual")}</p>
            <code className="font-mono text-sm tracking-wider break-all" data-testid="totp-secret">
              {setup ? groupSecret(setup.secret) : ""}
            </code>
          </div>
          <div className="w-full space-y-2">
            <p className="text-center text-sm font-medium">{t("enter_code")}</p>
            <OtpInput
              value={code}
              onChange={setCode}
              onComplete={(c) => confirm.mutate(c)}
              disabled={confirm.isPending}
              aria-label={t("enter_code")}
            />
            {confirm.isError && !(confirm.error instanceof ReauthCancelled) ? (
              <p className="text-destructive text-center text-sm" role="alert">
                {errorMessage(confirm.error)}
              </p>
            ) : null}
          </div>
          <Button
            className="w-full"
            disabled={confirm.isPending || code.length !== 6}
            onClick={() => confirm.mutate(code)}
          >
            {confirm.isPending ? <Spinner /> : null}
            {t("enable")}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}

export function TotpCard() {
  const t = useTranslations("security.totp")
  const errorMessage = useErrorMessage()
  const me = useMeData()
  const qc = useQueryClient()
  const withReauth = useReauth()
  const [setup, setSetup] = useState<Setup | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  const [confirmOff, setConfirmOff] = useState(false)
  const onError = (e: unknown) => {
    if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
  }

  const start = useMutation({
    mutationFn: () => withReauth(() => call(api.POST("/api/v1/me/totp/setup"))),
    onSuccess: setSetup,
    onError,
  })
  const disable = useMutation({
    mutationFn: () => withReauth(() => call(api.DELETE("/api/v1/me/totp"))),
    onSuccess: () => {
      setConfirmOff(false)
      toast.success(t("disabled"))
      void qc.invalidateQueries({ queryKey: keys.me })
    },
    onError: (e) => {
      setConfirmOff(false)
      onError(e)
    },
  })

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Smartphone className="text-muted-foreground size-4" />
          {t("title")}
          {me.mfa.totp ? (
            <Badge className="bg-success/15 text-success">{t("on")}</Badge>
          ) : (
            <Badge variant="outline">{t("off")}</Badge>
          )}
        </CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
        <CardAction>
          {me.mfa.totp ? (
            <Button variant="outline" onClick={() => setConfirmOff(true)}>
              {t("disable")}
            </Button>
          ) : (
            <Button onClick={() => start.mutate()} disabled={start.isPending}>
              {start.isPending ? <Spinner /> : null}
              {t("setup")}
            </Button>
          )}
        </CardAction>
      </CardHeader>
      {!me.mfa.totp ? (
        <CardContent>
          <p className="text-muted-foreground text-sm">{t("apps_hint")}</p>
        </CardContent>
      ) : null}
      <SetupDialog
        setup={setup}
        onClose={() => setSetup(null)}
        onEnabled={(c) => {
          setSetup(null)
          setCodes(c)
          toast.success(t("enabled"))
          void qc.invalidateQueries({ queryKey: keys.me })
        }}
      />
      <BackupCodesDialog codes={codes} onClose={() => setCodes(null)} />
      <ConfirmDestructive
        open={confirmOff}
        onOpenChange={setConfirmOff}
        title={t("disable_title")}
        description={t("disable_body")}
        actionLabel={t("disable")}
        pending={disable.isPending}
        onConfirm={() => disable.mutate()}
      />
    </Card>
  )
}
