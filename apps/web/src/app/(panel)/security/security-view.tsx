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
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Input } from "@orbiopanel/ui/components/input"
import { Label } from "@orbiopanel/ui/components/label"
import { Progress } from "@orbiopanel/ui/components/progress"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import { Switch } from "@orbiopanel/ui/components/switch"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { CircleAlert, CircleCheck, CircleHelp, CircleX, Plus, ShieldCheck, Trash2 } from "lucide-react"
import { useTranslations } from "next-intl"
import { useMemo, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { columnHelper, DataTable } from "@/components/data-table/data-table"
import { DateTime } from "@/components/date-time"
import { PageHeader } from "@/components/page-header"
import { ReauthCancelled, useReauth } from "@/components/reauth"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { CrowdSecCard } from "./crowdsec-card"
import { MalwareCard } from "./malware-card"
import { keys, useMeData, type FirewallBlock, type SecurityCheck, type SignIn } from "@/lib/queries"

export function SecurityView() {
  const t = useTranslations("security_centre")
  const tn = useTranslations("nav")
  const td = useTranslations("nav_description")
  const me = useMeData()
  // The address the block dialog opens with; null when it is closed.
  const [adding, setAdding] = useState<string | null>(null)
  return (
    <>
      <PageHeader title={tn("security")} description={td("security")} />
      {me.role !== "admin" ? (
        <div className="space-y-4">
          <MalwareCard />
          <Alert>
            <AlertDescription>{t("admins_only")}</AlertDescription>
          </Alert>
        </div>
      ) : (
        <div className="space-y-4">
          <Checklist />
          <MalwareCard />
          <Firewall adding={adding} setAdding={setAdding} />
          <CrowdSecCard />
          <SignIns onBlock={setAdding} />
        </div>
      )}
    </>
  )
}

const statusIcon = {
  pass: <CircleCheck className="text-success size-5" aria-hidden />,
  warn: <CircleAlert className="text-warning size-5" aria-hidden />,
  fail: <CircleX className="text-destructive size-5" aria-hidden />,
  unknown: <CircleHelp className="text-muted-foreground size-5" aria-hidden />,
} as const

function Checklist() {
  const t = useTranslations("security_centre")
  const q = useQuery({
    queryKey: keys.securityOverview,
    queryFn: () => call(api.GET("/api/v1/security/overview")),
  })
  if (!q.data) return <Skeleton className="h-64 w-full" />
  const o = q.data
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("checklist_title")}</h2>
        </CardTitle>
        <CardDescription>{t("checklist_desc", { passed: o.passed, total: o.total })}</CardDescription>
        <CardAction>
          <span className="text-2xl font-semibold tabular-nums" data-testid="security-score">
            {o.score}%
          </span>
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-4">
        <Progress value={o.score} aria-label={t("score_label")} />
        <ul className="divide-y" aria-label={t("checklist_title")}>
          {(o.checks ?? []).map((c) => (
            <CheckRow key={c.id} check={c} />
          ))}
        </ul>
      </CardContent>
    </Card>
  )
}

function CheckRow({ check: c }: { check: SecurityCheck }) {
  const t = useTranslations("security_centre")
  const detail = t(`check_${c.id}_${c.status}`, { count: c.count, value: c.value ?? "" })
  return (
    <li className="flex items-start gap-3 py-3" data-testid={`check-${c.id}`} data-status={c.status}>
      {statusIcon[c.status]}
      <div className="min-w-0 flex-1">
        <p className="font-medium">{t(`check_${c.id}`)}</p>
        <p className="text-muted-foreground text-sm">{detail}</p>
        {c.items && c.items.length > 0 ? (
          <p className="text-muted-foreground mt-1 truncate text-xs">{c.items.join(", ")}</p>
        ) : null}
      </div>
      <span className="sr-only">{t(`status_${c.status}`)}</span>
    </li>
  )
}

function parsePorts(s: string): number[] | null {
  const parts = s
    .split(/[\s,]+/)
    .map((p) => p.trim())
    .filter(Boolean)
  const out: number[] = []
  for (const p of parts) {
    if (!/^\d{1,5}$/.test(p)) return null
    const n = Number(p)
    if (n < 1 || n > 65535) return null
    out.push(n)
  }
  return out.length > 100 ? null : out
}

function Firewall({ adding, setAdding }: { adding: string | null; setAdding: (v: string | null) => void }) {
  const t = useTranslations("security_centre")
  const errorMessage = useErrorMessage()
  const withReauth = useReauth()
  const qc = useQueryClient()
  const [removing, setRemoving] = useState<FirewallBlock | null>(null)
  const q = useQuery({ queryKey: keys.firewall, queryFn: () => call(api.GET("/api/v1/security/firewall")) })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.firewall })
    void qc.invalidateQueries({ queryKey: keys.securityOverview })
    void qc.invalidateQueries({ queryKey: keys.signIns })
  }
  const remove = useMutation({
    mutationFn: (b: FirewallBlock) =>
      call(api.DELETE("/api/v1/security/firewall/blocks/{id}", { params: { path: { id: b.id } } })),
    onSuccess: () => {
      toast.success(t("block_removed"))
      setRemoving(null)
      refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const columns = useMemo(() => {
    const h = columnHelper<FirewallBlock>()
    return h.columns([
      h.accessor("address", {
        header: () => t("col_address"),
        cell: (c) => <code className="font-mono text-sm">{c.getValue()}</code>,
      }),
      h.accessor("reason", {
        header: () => t("col_reason"),
        cell: (c) => (c.getValue() === "" ? "–" : c.getValue()),
      }),
      h.accessor("expires_at", {
        header: () => t("col_expires"),
        cell: (c) => {
          const v = c.getValue()
          return v ? <DateTime value={v} relative /> : t("never_expires")
        },
      }),
      h.accessor("created_by", {
        header: () => t("col_by"),
        cell: (c) => (c.getValue() ? c.getValue() : "–"),
      }),
      h.display({
        id: "actions",
        cell: (c) => (
          <Button
            variant="ghost"
            size="icon"
            aria-label={t("remove_block", { address: c.row.original.address })}
            onClick={() => setRemoving(c.row.original)}
          >
            <Trash2 />
          </Button>
        ),
      }),
    ])
  }, [t])

  if (!q.data) return <Skeleton className="h-64 w-full" />
  const fw = q.data
  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("firewall_title")}</h2>
          </CardTitle>
          <CardDescription>{t("firewall_desc")}</CardDescription>
          <CardAction>
            {fw.available ? (
              <Badge variant={fw.active ? "secondary" : "outline"} data-testid="firewall-state">
                {fw.active ? t("firewall_active") : t("firewall_inactive")}
              </Badge>
            ) : null}
          </CardAction>
        </CardHeader>
        <CardContent className="space-y-4">
          {!fw.available ? (
            <Alert>
              <ShieldCheck />
              <AlertTitle>{t("firewall_off_title")}</AlertTitle>
              <AlertDescription>{t("firewall_off_desc")}</AlertDescription>
            </Alert>
          ) : null}
          {fw.apply_error ? (
            <Alert variant="destructive">
              <AlertDescription>{fw.apply_error}</AlertDescription>
            </Alert>
          ) : null}
          <FirewallForm
            key={`${String(fw.enabled)}-${(fw.tcp_ports ?? []).join()}-${(fw.udp_ports ?? []).join()}`}
            enabled={fw.enabled}
            tcp={fw.tcp_ports ?? []}
            udp={fw.udp_ports ?? []}
            always={fw.always_tcp_ports ?? []}
            disabled={!fw.available}
            onSave={(body) =>
              withReauth(() => call(api.PUT("/api/v1/security/firewall", { body })))
                .then(() => {
                  toast.success(t("firewall_saved"))
                  refresh()
                })
                .catch((e: unknown) => {
                  if (!(e instanceof ReauthCancelled)) toast.error(errorMessage(e))
                })
            }
          />
        </CardContent>
      </Card>
      <DataTable
        label={t("blocks_label")}
        columns={columns}
        data={fw.blocks ?? []}
        getRowId={(b) => b.id}
        isLoading={false}
        searchPlaceholder={t("search_blocks")}
        toolbar={
          <Button onClick={() => setAdding("")} disabled={!fw.available} data-testid="add-block">
            <Plus /> {t("add_block")}
          </Button>
        }
        empty={{ title: t("blocks_empty_title"), description: t("blocks_empty_desc"), icon: <ShieldCheck /> }}
      />
      {adding !== null ? (
        <BlockDialog
          initial={adding}
          onClose={() => setAdding(null)}
          onDone={() => {
            setAdding(null)
            refresh()
          }}
        />
      ) : null}
      <ConfirmDestructive
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={t("remove_title")}
        description={t("remove_desc", { address: removing?.address ?? "" })}
        actionLabel={t("remove")}
        onConfirm={() => removing && remove.mutate(removing)}
      />
    </>
  )
}

function FirewallForm({
  enabled: initialEnabled,
  tcp,
  udp,
  always,
  disabled,
  onSave,
}: {
  enabled: boolean
  tcp: number[]
  udp: number[]
  always: number[]
  disabled: boolean
  onSave: (body: { enabled: boolean; tcp_ports: number[]; udp_ports: number[] }) => Promise<void>
}) {
  const t = useTranslations("security_centre")
  const [enabled, setEnabled] = useState(initialEnabled)
  const [tcpText, setTcp] = useState(tcp.join(", "))
  const [udpText, setUdp] = useState(udp.join(", "))
  const [saving, setSaving] = useState(false)
  const tcpPorts = parsePorts(tcpText)
  const udpPorts = parsePorts(udpText)
  return (
    <form
      noValidate
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault()
        if (!tcpPorts || !udpPorts) return
        setSaving(true)
        void onSave({ enabled, tcp_ports: tcpPorts, udp_ports: udpPorts }).finally(() => setSaving(false))
      }}
    >
      <div className="flex items-center gap-3">
        <Switch
          id="firewall-enabled"
          checked={enabled}
          onCheckedChange={setEnabled}
          disabled={disabled}
          data-testid="firewall-enabled"
        />
        <Label htmlFor="firewall-enabled">{t("enabled_label")}</Label>
      </div>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="space-y-2">
          <Label htmlFor="fw-tcp">{t("tcp_label")}</Label>
          <Input
            id="fw-tcp"
            value={tcpText}
            onChange={(e) => setTcp(e.target.value)}
            aria-invalid={!tcpPorts}
            aria-describedby="fw-tcp-help"
            disabled={disabled}
          />
          <p
            id="fw-tcp-help"
            className={tcpPorts ? "text-muted-foreground text-sm" : "text-destructive text-sm"}
          >
            {tcpPorts ? t("tcp_help", { ports: always.join(", ") }) : t("ports_invalid")}
          </p>
        </div>
        <div className="space-y-2">
          <Label htmlFor="fw-udp">{t("udp_label")}</Label>
          <Input
            id="fw-udp"
            value={udpText}
            onChange={(e) => setUdp(e.target.value)}
            aria-invalid={!udpPorts}
            aria-describedby="fw-udp-help"
            disabled={disabled}
          />
          <p
            id="fw-udp-help"
            className={udpPorts ? "text-muted-foreground text-sm" : "text-destructive text-sm"}
          >
            {udpPorts ? t("udp_help") : t("ports_invalid")}
          </p>
        </div>
      </div>
      <Button
        type="submit"
        disabled={disabled || saving || !tcpPorts || !udpPorts}
        data-testid="save-firewall"
      >
        {t("save")}
      </Button>
    </form>
  )
}

const DURATIONS = ["1", "24", "168", "720", "0"] as const

function BlockDialog({
  initial,
  onClose,
  onDone,
}: {
  initial: string
  onClose: () => void
  onDone: () => void
}) {
  const t = useTranslations("security_centre")
  const errorMessage = useErrorMessage()
  const [address, setAddress] = useState(initial)
  const [reason, setReason] = useState(initial ? t("reason_failed_sign_ins") : "")
  const [hours, setHours] = useState<string>("24")
  const create = useMutation({
    mutationFn: () =>
      call(
        api.POST("/api/v1/security/firewall/blocks", {
          body: { address: address.trim(), reason: reason.trim(), hours: Number(hours) },
        }),
      ),
    onSuccess: (b) => {
      toast.success(t("blocked", { address: b.address }))
      onDone()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault()
            if (address.trim()) create.mutate()
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("add_block")}</DialogTitle>
            <DialogDescription>{t("add_block_desc")}</DialogDescription>
          </DialogHeader>
          <div className="my-4 space-y-4">
            <div className="space-y-2">
              <Label htmlFor="block-address">{t("address_label")}</Label>
              <Input
                id="block-address"
                value={address}
                onChange={(e) => setAddress(e.target.value)}
                placeholder="203.0.113.7"
                autoComplete="off"
                autoFocus
                maxLength={64}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="block-reason">{t("reason_label")}</Label>
              <Input
                id="block-reason"
                value={reason}
                onChange={(e) => setReason(e.target.value)}
                maxLength={200}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="block-duration">{t("duration_label")}</Label>
              <Select value={hours} onValueChange={setHours}>
                <SelectTrigger id="block-duration" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {DURATIONS.map((d) => (
                    <SelectItem key={d} value={d}>
                      {t(`duration_${d}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={!address.trim() || create.isPending} data-testid="confirm-block">
              {t("block")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function SignIns({ onBlock }: { onBlock: (ip: string) => void }) {
  const t = useTranslations("security_centre")
  const [failed, setFailed] = useState(false)
  const q = useQuery({
    queryKey: [...keys.signIns, failed],
    queryFn: () => call(api.GET("/api/v1/security/sign-ins", { params: { query: { failed } } })),
  })
  const columns = useMemo(() => {
    const h = columnHelper<SignIn>()
    return h.columns([
      h.accessor("at", {
        header: () => t("col_when"),
        cell: (c) => <DateTime value={c.getValue()} relative />,
      }),
      h.accessor("email", { header: () => t("col_email") }),
      h.accessor("ip", {
        header: () => t("col_ip"),
        cell: (c) => <code className="font-mono text-sm">{c.getValue() ?? "–"}</code>,
      }),
      h.accessor("method", { header: () => t("col_method"), cell: (c) => t(`method_${c.getValue()}`) }),
      h.accessor("result", {
        header: () => t("col_result"),
        cell: (c) => (
          <Badge
            variant={
              c.getValue() === "success" || c.getValue() === "mfa_required" ? "secondary" : "destructive"
            }
          >
            {t(`result_${c.getValue()}`)}
          </Badge>
        ),
      }),
    ])
  }, [t])
  const d = q.data
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("signins_title")}</h2>
        </CardTitle>
        <CardDescription>
          {d ? t("signins_desc", { ok: d.succeeded_24h, failed: d.failed_24h }) : t("signins_loading")}
        </CardDescription>
        <CardAction>
          <div className="flex items-center gap-2">
            <Switch id="failed-only" checked={failed} onCheckedChange={setFailed} />
            <Label htmlFor="failed-only">{t("failed_only")}</Label>
          </div>
        </CardAction>
      </CardHeader>
      <CardContent className="space-y-4">
        {d && (d.top_failed_ips ?? []).length > 0 ? (
          <div>
            <h3 className="mb-2 text-sm font-medium">{t("top_ips_title")}</h3>
            <ul className="divide-y rounded-md border" aria-label={t("top_ips_title")}>
              {(d.top_failed_ips ?? []).map((ip) => (
                <li key={ip.ip} className="flex items-center gap-3 px-3 py-2 text-sm">
                  <code className="flex-1 font-mono">{ip.ip}</code>
                  <span className="text-muted-foreground">{t("attempts", { count: ip.attempts })}</span>
                  {ip.blocked ? (
                    <Badge variant="outline">{t("already_blocked")}</Badge>
                  ) : (
                    <Button variant="outline" size="sm" onClick={() => onBlock(ip.ip)}>
                      {t("block")}
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        <DataTable
          label={t("signins_title")}
          columns={columns}
          data={d?.events ?? undefined}
          getRowId={(e) => e.id}
          isLoading={q.isPending}
          empty={{ title: t("signins_empty"), description: "", icon: <ShieldCheck /> }}
        />
      </CardContent>
    </Card>
  )
}
