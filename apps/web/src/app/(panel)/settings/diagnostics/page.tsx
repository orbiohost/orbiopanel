"use client"

import { Alert, AlertDescription } from "@orbiopanel/ui/components/alert"
import { Button } from "@orbiopanel/ui/components/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@orbiopanel/ui/components/card"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation } from "@tanstack/react-query"
import { Stethoscope } from "lucide-react"
import { useTranslations } from "next-intl"
import { useState } from "react"
import { toast } from "sonner"

import { JobProgress } from "@/components/job-progress/job-progress"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { useMeData } from "@/lib/queries"

// Runs the diagnostics job (Postgres, Redis, the root agent and the audit
// chain) and streams its log. It exercises the whole pipeline end to end:
// API -> Asynq -> worker -> agent -> Redis pub/sub -> WebSocket.
export default function DiagnosticsPage() {
  const t = useTranslations("diagnostics")
  const errorMessage = useErrorMessage()
  const me = useMeData()
  const [jobId, setJobId] = useState<string | null>(null)
  const [running, setRunning] = useState(false)
  const run = useMutation({
    mutationFn: () => call(api.POST("/api/v1/system/diagnostics")),
    onSuccess: (job) => {
      setJobId(job.id)
      setRunning(true)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  if (me.role !== "admin") {
    return (
      <Alert>
        <AlertDescription>{t("admins_only")}</AlertDescription>
      </Alert>
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Stethoscope className="text-muted-foreground size-4" /> {t("title")}
        </CardTitle>
        <CardDescription>{t("subtitle")}</CardDescription>
        <CardAction>
          <Button
            onClick={() => run.mutate()}
            disabled={run.isPending || running}
            data-testid="run-diagnostics"
          >
            {run.isPending || running ? <Spinner /> : null}
            {t("run")}
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        {jobId ? (
          <JobProgress
            key={jobId}
            jobId={jobId}
            onDone={(status) => {
              setRunning(false)
              if (status === "succeeded") toast.success(t("passed"))
              else toast.error(t("failed"))
            }}
          />
        ) : (
          <p className="text-muted-foreground text-sm">{t("idle")}</p>
        )}
      </CardContent>
    </Card>
  )
}
