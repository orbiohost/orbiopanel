package jobs

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// Cron (PLAN P1-D11). The crontab is written from the cron_jobs rows
// whenever they change and on every account apply. Runs are read back
// from the account's home: by the scheduled TypeCronCollect task, and when
// someone opens a job's run history.
const (
	// TypeCronCollect reads new runs of every active account's jobs and
	// sends failure notices.
	TypeCronCollect = "system:cron_collect"
	// CronCollectEvery is how often it runs.
	CronCollectEvery = time.Minute
	// MaxCronJobsPerAccount is the panel's limit (the agent allows 100).
	MaxCronJobsPerAccount = 50
	// CronRunLost is how long after its start a run without a result is
	// shown as interrupted: the runner stops a job after one hour.
	CronRunLost = 70 * time.Minute
	// cronNoticeWindow: only runs that finished this recently notify, so
	// turning notices on does not report old failures.
	cronNoticeWindow = 15 * time.Minute
)

// CrontabFor returns the enabled jobs as the agent writes them.
func CrontabFor(rows []sqlc.CronJob) []agentclient.CronJob {
	out := make([]agentclient.CronJob, 0, len(rows))
	for _, r := range rows {
		if r.Enabled {
			out = append(out, agentclient.CronJob{ID: r.ID.String(), Schedule: r.Schedule, Command: r.Command})
		}
	}
	return out
}

// CronTarget is one job whose runs are read.
type CronTarget struct {
	JobID       uuid.UUID
	Account     agentclient.Account
	AccountID   uuid.UUID
	OwnerID     uuid.UUID
	Command     string
	Notify      bool
	AccountName string
}

// CollectCronRuns stores the job's new runs and results, keeps the newest
// 20, and notifies the account's owner of a new failure (at most one
// notice per job per hour) when the job asks for it.
func CollectCronRuns(ctx context.Context, q *sqlc.Queries, ag *agentclient.Client, t CronTarget) error {
	since, err := q.CronRunsSince(ctx, t.JobID)
	if err != nil {
		return err
	}
	runs, err := ag.CronRunResults(ctx, t.Account, t.JobID.String(), since)
	if err != nil {
		return err
	}
	var failed *sqlc.CronRun
	for _, r := range runs {
		p := sqlc.UpsertCronRunParams{
			CronJobID: t.JobID, StartedNs: r.GetStartedUnixNano(), StartedAt: time.Unix(0, r.GetStartedUnixNano()).UTC(),
			Output: cronOutput(r.GetOutput()), OutputTruncated: r.GetOutputTruncated(),
		}
		if end := r.GetFinishedUnixNano(); end != 0 {
			f := time.Unix(0, end).UTC()
			code := r.GetExitCode()
			p.FinishedAt, p.ExitCode = &f, &code
		}
		rows, err := q.UpsertCronRun(ctx, p)
		if err != nil {
			return err
		}
		for i := range rows {
			row := rows[i]
			if row.ExitCode != nil && *row.ExitCode != 0 && time.Since(*row.FinishedAt) < cronNoticeWindow {
				failed = &row
			}
		}
	}
	if len(runs) > 0 {
		if err := q.PruneCronRuns(ctx, t.JobID); err != nil {
			return err
		}
	}
	if failed == nil || !t.Notify {
		return nil
	}
	claimed, err := q.ClaimCronNotice(ctx, t.JobID)
	if err != nil || len(claimed) == 0 {
		return err
	}
	link := "/cron?account=" + t.AccountID.String() + "&job=" + t.JobID.String()
	return q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: t.OwnerID, Kind: "cron", Title: "Cron job failed",
		Body: fmt.Sprintf("A cron job in %s exited with status %d: %s", t.AccountName, *failed.ExitCode, cronSummary(t.Command)),
		Link: &link,
	})
}

// cronOutput makes recorded output storable text: valid UTF-8 without NUL
// (PostgreSQL text cannot hold it). It is shown as plain text only.
func cronOutput(b []byte) string {
	s := strings.ToValidUTF8(string(b), "�")
	return strings.ReplaceAll(s, "\x00", "")
}

// cronSummary shortens a command for a notification.
func cronSummary(c string) string {
	if utf8.RuneCountInString(c) <= 80 {
		return c
	}
	r := []rune(c)
	return string(r[:79]) + "…"
}

// cronCollect is the scheduled read of every active account's runs.
// Failures are logged per job and do not stop the others.
func (w *Worker) cronCollect(ctx context.Context, _ *asynq.Task) error {
	targets, err := w.Q.CronCollectTargets(ctx)
	if err != nil {
		return err
	}
	for _, t := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := CollectCronRuns(ctx, w.Q, w.Agent, CronTarget{
			JobID: t.ID, AccountID: t.AccountID, OwnerID: t.OwnerID, Command: t.Command, Notify: t.NotifyOnFailure,
			AccountName: t.AccountName, Account: agentclient.Account{Name: t.AccountName, UID: uint32(t.LinuxUid)}, //nolint:gosec // CHECK constraint keeps it in 20000..59999
		})
		if err != nil {
			w.Log.Warn("cron.collect", "account", t.AccountName, "job", t.ID, "code", agentclient.ErrorCode(err))
		}
	}
	return nil
}

// applyCron writes the account's crontab from its rows (account apply).
func (w *Worker) applyCron(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	rows, err := w.Q.ListCronJobs(ctx, a.ID)
	if err != nil {
		return err
	}
	jobs := CrontabFor(rows)
	if err := w.Agent.WriteCrontab(ctx, agentAccount(a), jobs); err != nil {
		return agentFailure(err)
	}
	if len(jobs) > 0 {
		rec.Log(ctx, "info", "✓ Cron: %d job(s) scheduled", len(jobs))
	}
	return nil
}
