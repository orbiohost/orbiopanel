"use client"

import { Alert, AlertDescription, AlertTitle } from "@orbiopanel/ui/components/alert"
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@orbiopanel/ui/components/alert-dialog"
import { Badge } from "@orbiopanel/ui/components/badge"
import { Button } from "@orbiopanel/ui/components/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@orbiopanel/ui/components/card"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Copy, GitBranch, KeyRound, RefreshCw, Trash2, Webhook } from "lucide-react"
import { useTranslations } from "next-intl"
import { useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { DateTime } from "@/components/date-time"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys } from "@/lib/queries"

function CopyField({ label, value, testId }: { label: string; value: string; testId?: string }) {
  const t = useTranslations("apps")
  return (
    <div className="space-y-1">
      <p className="text-muted-foreground text-xs font-medium">{label}</p>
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
          aria-label={t("git_copy", { what: label })}
          onClick={() => void navigator.clipboard.writeText(value).then(() => toast.success(t("git_copied")))}
        >
          <Copy />
        </Button>
      </div>
    </div>
  )
}

/**
 * Repository access (PLAN P2-D5, P2-D6): the app's deploy key for a private
 * repository over SSH, the Git server's pinned host key, and the webhook
 * that deploys on push. The webhook secret is shown once.
 */
export function GitAccessCard({ appId }: { appId: string }) {
  const t = useTranslations("apps")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const [confirm, setConfirm] = useState<
    null | "replace_key" | "remove_key" | "forget_host" | "rotate_hook" | "remove_hook"
  >(null)
  const [secret, setSecret] = useState<{ url: string; secret: string } | null>(null)
  const q = useQuery({
    queryKey: keys.appGitAccess(appId),
    queryFn: () => call(api.GET("/api/v1/apps/{id}/git-access", { params: { path: { id: appId } } })),
  })
  const path = { params: { path: { id: appId } } }
  const done = (msg: string) => () => {
    toast.success(msg)
    setConfirm(null)
    void qc.invalidateQueries({ queryKey: keys.appGitAccess(appId) })
  }
  const createKey = useMutation({
    mutationFn: () => call(api.POST("/api/v1/apps/{id}/deploy-key", path)),
    onSuccess: done(t("git_key_created")),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const removeKey = useMutation({
    mutationFn: () => call(api.DELETE("/api/v1/apps/{id}/deploy-key", path)),
    onSuccess: done(t("git_key_removed")),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const forgetHost = useMutation({
    mutationFn: () => call(api.DELETE("/api/v1/apps/{id}/git-host-key", path)),
    onSuccess: done(t("git_host_forgotten")),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const createHook = useMutation({
    mutationFn: () => call(api.POST("/api/v1/apps/{id}/webhook", path)),
    onSuccess: (r) => {
      setConfirm(null)
      setSecret({ url: r.webhook?.url ?? "", secret: r.secret })
      void qc.invalidateQueries({ queryKey: keys.appGitAccess(appId) })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const removeHook = useMutation({
    mutationFn: () => call(api.DELETE("/api/v1/apps/{id}/webhook", path)),
    onSuccess: done(t("git_hook_removed")),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const g = q.data

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <GitBranch className="text-muted-foreground size-4" /> <h2>{t("git_title")}</h2>
        </CardTitle>
        <CardDescription>{t("git_desc")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-6">
        {q.isPending ? (
          <Skeleton className="h-24 w-full" />
        ) : q.isError ? (
          <p className="text-destructive text-sm">{errorMessage(q.error)}</p>
        ) : g ? (
          <>
            {g.ssh && !g.deploy_key ? (
              <Alert>
                <KeyRound />
                <AlertTitle>{t("git_key_needed_title")}</AlertTitle>
                <AlertDescription>{t("git_key_needed")}</AlertDescription>
              </Alert>
            ) : null}

            <section className="space-y-3" aria-labelledby="git-key-heading">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 id="git-key-heading" className="flex items-center gap-2 text-sm font-medium">
                  <KeyRound className="text-muted-foreground size-4" /> {t("git_key_title")}
                </h3>
                {g.deploy_key ? (
                  <div className="flex gap-2">
                    <Button variant="outline" size="sm" onClick={() => setConfirm("replace_key")}>
                      <RefreshCw /> {t("git_key_replace")}
                    </Button>
                    <Button variant="outline" size="sm" onClick={() => setConfirm("remove_key")}>
                      <Trash2 /> {t("git_key_remove")}
                    </Button>
                  </div>
                ) : (
                  <Button
                    size="sm"
                    onClick={() => createKey.mutate()}
                    disabled={createKey.isPending}
                    data-testid="create-deploy-key"
                  >
                    {t("git_key_create")}
                  </Button>
                )}
              </div>
              {g.deploy_key ? (
                <>
                  <CopyField
                    label={t("git_key_public")}
                    value={g.deploy_key.public_key}
                    testId="deploy-key-public"
                  />
                  <p className="text-muted-foreground text-xs">
                    {t("git_key_fingerprint", { fingerprint: g.deploy_key.fingerprint })} ·{" "}
                    <DateTime value={g.deploy_key.created_at} />
                  </p>
                  <p className="text-muted-foreground text-sm">{t("git_key_help")}</p>
                </>
              ) : (
                <p className="text-muted-foreground text-sm">{t("git_key_none")}</p>
              )}
              {g.host_key ? (
                <div className="flex flex-wrap items-center gap-2 text-sm">
                  <Badge variant="outline">{t("git_host_pinned")}</Badge>
                  <code className="font-mono text-xs break-all">{g.host_key.fingerprint}</code>
                  <Button variant="ghost" size="sm" onClick={() => setConfirm("forget_host")}>
                    {t("git_host_forget")}
                  </Button>
                </div>
              ) : null}
            </section>

            <section className="space-y-3" aria-labelledby="git-hook-heading">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 id="git-hook-heading" className="flex items-center gap-2 text-sm font-medium">
                  <Webhook className="text-muted-foreground size-4" /> {t("git_hook_title")}
                </h3>
                {g.webhook ? (
                  <div className="flex gap-2">
                    <Button variant="outline" size="sm" onClick={() => setConfirm("rotate_hook")}>
                      <RefreshCw /> {t("git_hook_rotate")}
                    </Button>
                    <Button variant="outline" size="sm" onClick={() => setConfirm("remove_hook")}>
                      <Trash2 /> {t("git_hook_remove")}
                    </Button>
                  </div>
                ) : (
                  <Button
                    size="sm"
                    onClick={() => createHook.mutate()}
                    disabled={createHook.isPending}
                    data-testid="create-webhook"
                  >
                    {t("git_hook_create")}
                  </Button>
                )}
              </div>
              {g.webhook ? (
                <CopyField label={t("git_hook_url")} value={g.webhook.url} testId="webhook-url" />
              ) : (
                <p className="text-muted-foreground text-sm">{t("git_hook_none")}</p>
              )}
            </section>
          </>
        ) : null}
      </CardContent>

      <ConfirmDestructive
        open={confirm === "replace_key" || confirm === "remove_key"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={confirm === "replace_key" ? t("git_key_replace_title") : t("git_key_remove_title")}
        description={t("git_key_change_desc")}
        actionLabel={confirm === "replace_key" ? t("git_key_replace") : t("git_key_remove")}
        onConfirm={() => (confirm === "replace_key" ? createKey.mutate() : removeKey.mutate())}
      />
      <ConfirmDestructive
        open={confirm === "forget_host"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={t("git_host_forget_title")}
        description={t("git_host_forget_desc")}
        actionLabel={t("git_host_forget")}
        onConfirm={() => forgetHost.mutate()}
      />
      <ConfirmDestructive
        open={confirm === "rotate_hook" || confirm === "remove_hook"}
        onOpenChange={(o) => !o && setConfirm(null)}
        title={confirm === "rotate_hook" ? t("git_hook_rotate_title") : t("git_hook_remove_title")}
        description={confirm === "rotate_hook" ? t("git_hook_rotate_desc") : t("git_hook_remove_desc")}
        actionLabel={confirm === "rotate_hook" ? t("git_hook_rotate") : t("git_hook_remove")}
        onConfirm={() => (confirm === "rotate_hook" ? createHook.mutate() : removeHook.mutate())}
      />

      <AlertDialog open={secret !== null} onOpenChange={(o) => !o && setSecret(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("git_hook_secret_title")}</AlertDialogTitle>
            <AlertDialogDescription>{t("git_hook_secret_desc")}</AlertDialogDescription>
          </AlertDialogHeader>
          {secret ? (
            <div className="space-y-3">
              <CopyField label={t("git_hook_url")} value={secret.url} />
              <CopyField label={t("git_hook_secret")} value={secret.secret} testId="webhook-secret" />
              <ul className="text-muted-foreground list-disc space-y-1 ps-5 text-sm">
                <li>{t("git_hook_github")}</li>
                <li>{t("git_hook_gitlab")}</li>
              </ul>
            </div>
          ) : null}
          <AlertDialogFooter>
            <Button onClick={() => setSecret(null)}>{t("git_hook_secret_done")}</Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  )
}
