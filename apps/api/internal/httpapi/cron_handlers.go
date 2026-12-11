package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// cronNextRuns is how many upcoming run times a job shows.
const cronNextRuns = 3

type cronRunBody struct {
	ID         int64      `json:"id"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	ExitCode   *int32     `json:"exit_code,omitempty"`
	Status     string     `json:"status" enum:"running,succeeded,failed,interrupted" doc:"interrupted: no result, most likely because the container stopped during the run"`
	// Output is only in the run history, not in the job list.
	Output          *string `json:"output,omitempty" doc:"stdout and stderr together, the first 64 KiB; written by the job, so plain text only"`
	OutputTruncated bool    `json:"output_truncated"`
}

type cronJobBody struct {
	ID              uuid.UUID    `json:"id"`
	AccountID       uuid.UUID    `json:"account_id"`
	Schedule        string       `json:"schedule" example:"*/15 * * * *" doc:"Five fields or an @macro, in UTC"`
	Command         string       `json:"command" example:"wp cron event run --due-now"`
	Enabled         bool         `json:"enabled"`
	NotifyOnFailure bool         `json:"notify_on_failure"`
	NextRuns        []time.Time  `json:"next_runs" doc:"The next few run times; empty when the job is off"`
	LastRun         *cronRunBody `json:"last_run,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

func toCronRun(r sqlc.CronRun, withOutput bool) cronRunBody {
	b := cronRunBody{ID: r.ID, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, ExitCode: r.ExitCode, OutputTruncated: r.OutputTruncated}
	switch {
	case r.ExitCode != nil && *r.ExitCode == 0:
		b.Status = "succeeded"
	case r.ExitCode != nil:
		b.Status = "failed"
	case time.Since(r.StartedAt) > jobs.CronRunLost:
		b.Status = "interrupted"
	default:
		b.Status = "running"
	}
	if withOutput {
		out := r.Output
		b.Output = &out
	}
	return b
}

func toCronJob(j sqlc.CronJob, last *sqlc.CronRun) cronJobBody {
	b := cronJobBody{
		ID: j.ID, AccountID: j.AccountID, Schedule: j.Schedule, Command: j.Command, Enabled: j.Enabled,
		NotifyOnFailure: j.NotifyOnFailure, NextRuns: []time.Time{}, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
	}
	if j.Enabled {
		if spec, err := validate.ParseCronSchedule(j.Schedule); err == nil {
			b.NextRuns = spec.Next(time.Now(), cronNextRuns)
		}
	}
	if last != nil {
		r := toCronRun(*last, false)
		b.LastRun = &r
	}
	return b
}

var cronErrorStatus = map[string]int{
	"account_missing": http.StatusConflict, "runtime_unavailable": http.StatusServiceUnavailable,
}

func (s *Server) cronErr(err error) error {
	code := agentclient.ErrorCode(err)
	if st, ok := cronErrorStatus[code]; ok {
		return apiErr(st, code)
	}
	if code != "agent_unavailable" {
		s.Log.Warn("agent.cron", "err", err)
		code = "agent_error"
	}
	return apiErr(http.StatusBadGateway, code)
}

// cronAccount loads the account for a cron call: CronRead or CronWrite, no
// access while it is being deleted, read-only while suspended, and the
// per-user rate limit on changes.
func (s *Server) cronAccount(ctx context.Context, id uuid.UUID, write bool) (sqlc.HostingAccount, uuid.UUID, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, uuid.Nil, err
	}
	action := authz.CronRead
	if write {
		action = authz.CronWrite
	}
	a, owner, err := s.loadAccountFor(ctx, id, action)
	if err != nil {
		return a, uuid.Nil, err
	}
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return a, uuid.Nil, apiErr(http.StatusConflict, "account_deleting")
	}
	if write {
		if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
			return a, uuid.Nil, apiErr(http.StatusConflict, "account_suspended")
		}
		if err := s.limit(ctx, ratelimit.CronPerUser, p.UserID.String()); err != nil {
			return a, uuid.Nil, err
		}
	}
	return a, owner.ID, nil
}

func (s *Server) loadCronJobFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.CronJob, sqlc.HostingAccount, uuid.UUID, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.CronJob{}, sqlc.HostingAccount{}, uuid.Nil, err
	}
	j, err := s.Q.GetCronJob(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, sqlc.HostingAccount{}, uuid.Nil, errNotFound()
	} else if err != nil {
		return j, sqlc.HostingAccount{}, uuid.Nil, errInternal()
	}
	a, owner, err := s.cronAccount(ctx, j.AccountID, write)
	return j, a, owner, err
}

// cronChange runs fn in a transaction holding the account's row lock, then
// writes the account's whole crontab from the rows as they now are. If the
// agent refuses, nothing is stored.
func (s *Server) cronChange(ctx context.Context, a sqlc.HostingAccount, fn func(q *sqlc.Queries) error) error {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if _, err := q.LockHostingAccount(ctx, a.ID); err != nil {
			return err
		}
		if err := fn(q); err != nil {
			return err
		}
		rows, err := q.ListCronJobs(ctx, a.ID)
		if err != nil {
			return err
		}
		if err := s.Agent.WriteCrontab(ctx, agentAccount(a), jobs.CrontabFor(rows)); err != nil {
			return s.cronErr(err)
		}
		return nil
	})
	var he huma.StatusError
	if err == nil || errors.As(err, &he) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound()
	}
	s.Log.Error("cron.change", "err", err)
	return errInternal()
}

// auditCron records a change. Commands can hold secrets (API tokens in a
// curl line), so the log keeps a hash of the command, not the command.
func (s *Server) auditCron(ctx context.Context, a sqlc.HostingAccount, action string, j sqlc.CronJob, err error) {
	result := audit.Success
	meta := map[string]any{"account": a.Name}
	if j.Command != "" {
		h := sha256.Sum256([]byte(j.Command))
		meta["schedule"], meta["enabled"], meta["command_sha256"] = j.Schedule, j.Enabled, hex.EncodeToString(h[:8])
	}
	if err != nil {
		var he huma.StatusError
		if !errors.As(err, &he) {
			return
		}
		result = audit.Error
		meta["error"] = he.Error()
	}
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "cron_job", TargetID: j.ID.String(), Result: result, Metadata: meta})
}

func (s *Server) cronJobBodies(ctx context.Context, a sqlc.HostingAccount) ([]cronJobBody, error) {
	rows, err := s.Q.ListCronJobs(ctx, a.ID)
	if err != nil {
		return nil, errInternal()
	}
	lasts, err := s.Q.LastCronRuns(ctx, a.ID)
	if err != nil {
		return nil, errInternal()
	}
	byJob := map[uuid.UUID]*sqlc.CronRun{}
	for i := range lasts {
		byJob[lasts[i].CronJobID] = &lasts[i]
	}
	out := make([]cronJobBody, 0, len(rows))
	for _, j := range rows {
		out = append(out, toCronJob(j, byJob[j.ID]))
	}
	return out, nil
}

func (s *Server) cronJobBody(ctx context.Context, a sqlc.HostingAccount, id uuid.UUID) (cronJobBody, error) {
	all, err := s.cronJobBodies(ctx, a)
	if err != nil {
		return cronJobBody{}, err
	}
	for _, j := range all {
		if j.ID == id {
			return j, nil
		}
	}
	return cronJobBody{}, errNotFound()
}

func checkCronInput(schedule, command string) (string, string, error) {
	sched, _, err := validate.CronSchedule(schedule)
	switch {
	case errors.Is(err, validate.ErrCronNeverRuns):
		return "", "", apiErr(http.StatusUnprocessableEntity, "cron_schedule_never_runs")
	case err != nil:
		return "", "", apiErr(http.StatusUnprocessableEntity, "invalid_cron_schedule")
	}
	cmd, err := validate.CronCommand(command)
	if err != nil {
		return "", "", apiErr(http.StatusUnprocessableEntity, "invalid_cron_command")
	}
	return sched, cmd, nil
}

func (s *Server) registerCron() {
	tags := []string{"cron"}
	type accountIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type idIn struct {
		ID uuid.UUID `path:"id"`
	}
	type jobOut struct{ Body cronJobBody }

	type listOut struct {
		Body struct {
			Items    []cronJobBody `json:"items"`
			Limit    int           `json:"limit" doc:"How many jobs this account may have"`
			Timezone string        `json:"timezone" example:"UTC" doc:"The time zone schedules are read in"`
		}
	}
	huma.Register(s.api, op("listCronJobs", http.MethodGet, "/api/v1/accounts/{id}/cron", "List a hosting account's cron jobs with their last run and next run times", tags, false),
		func(ctx context.Context, in *accountIn) (*listOut, error) {
			a, _, err := s.cronAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			items, err := s.cronJobBodies(ctx, a)
			if err != nil {
				return nil, err
			}
			o := &listOut{}
			o.Body.Items, o.Body.Limit, o.Body.Timezone = items, jobs.MaxCronJobsPerAccount, "UTC"
			return o, nil
		})

	type previewIn struct {
		Body struct {
			Schedule string `json:"schedule" minLength:"1" maxLength:"128" example:"0 3 * * mon-fri"`
		}
	}
	type previewOut struct {
		Body struct {
			Schedule string      `json:"schedule" doc:"As it will be stored: names become numbers"`
			NextRuns []time.Time `json:"next_runs"`
		}
	}
	huma.Register(s.api, op("previewCronSchedule", http.MethodPost, "/api/v1/cron/preview", "Check a schedule and show its next run times", tags, false),
		func(ctx context.Context, in *previewIn) (*previewOut, error) {
			if _, err := s.active(ctx); err != nil {
				return nil, err
			}
			norm, spec, err := validate.CronSchedule(in.Body.Schedule)
			switch {
			case errors.Is(err, validate.ErrCronNeverRuns):
				return nil, apiErr(http.StatusUnprocessableEntity, "cron_schedule_never_runs")
			case err != nil:
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_cron_schedule")
			}
			o := &previewOut{}
			o.Body.Schedule, o.Body.NextRuns = norm, spec.Next(time.Now(), cronNextRuns)
			return o, nil
		})

	type createIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Schedule        string `json:"schedule" minLength:"1" maxLength:"128" example:"*/15 * * * *" doc:"Five fields (minute hour day month weekday) or @hourly, @daily, @weekly, @monthly, @yearly; UTC"`
			Command         string `json:"command" minLength:"1" maxLength:"4096" example:"wp cron event run --due-now" doc:"Run with bash in the account's home, as its user, inside its container"`
			Enabled         *bool  `json:"enabled,omitempty" doc:"Default true"`
			NotifyOnFailure bool   `json:"notify_on_failure,omitempty"`
		}
	}
	created := op("createCronJob", http.MethodPost, "/api/v1/accounts/{id}/cron", "Add a cron job to a hosting account", tags, false)
	created.DefaultStatus = http.StatusCreated
	huma.Register(s.api, created, func(ctx context.Context, in *createIn) (*jobOut, error) {
		sched, cmd, err := checkCronInput(in.Body.Schedule, in.Body.Command)
		if err != nil {
			return nil, err
		}
		a, _, err := s.cronAccount(ctx, in.AccountID, true)
		if err != nil {
			return nil, err
		}
		enabled := in.Body.Enabled == nil || *in.Body.Enabled
		var row sqlc.CronJob
		err = s.cronChange(ctx, a, func(q *sqlc.Queries) error {
			n, err := q.CountCronJobs(ctx, a.ID)
			if err != nil {
				return err
			}
			if n >= jobs.MaxCronJobsPerAccount {
				return apiErr(http.StatusConflict, "cron_limit_reached")
			}
			row, err = q.CreateCronJob(ctx, sqlc.CreateCronJobParams{
				AccountID: a.ID, Schedule: sched, Command: cmd, Enabled: enabled, NotifyOnFailure: in.Body.NotifyOnFailure,
			})
			return err
		})
		s.auditCron(ctx, a, "cron.create", row, err)
		if err != nil {
			return nil, err
		}
		b, err := s.cronJobBody(ctx, a, row.ID)
		if err != nil {
			return nil, err
		}
		return &jobOut{Body: b}, nil
	})

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Schedule        *string `json:"schedule,omitempty" minLength:"1" maxLength:"128"`
			Command         *string `json:"command,omitempty" minLength:"1" maxLength:"4096"`
			Enabled         *bool   `json:"enabled,omitempty"`
			NotifyOnFailure *bool   `json:"notify_on_failure,omitempty"`
		}
	}
	huma.Register(s.api, op("updateCronJob", http.MethodPatch, "/api/v1/cron/{id}", "Change a cron job, or turn it on or off", tags, false),
		func(ctx context.Context, in *updateIn) (*jobOut, error) {
			j, a, _, err := s.loadCronJobFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			p := sqlc.UpdateCronJobParams{ID: j.ID, Schedule: j.Schedule, Command: j.Command, Enabled: j.Enabled, NotifyOnFailure: j.NotifyOnFailure}
			sched, cmd := j.Schedule, j.Command
			if in.Body.Schedule != nil {
				sched = *in.Body.Schedule
			}
			if in.Body.Command != nil {
				cmd = *in.Body.Command
			}
			if p.Schedule, p.Command, err = checkCronInput(sched, cmd); err != nil {
				return nil, err
			}
			if in.Body.Enabled != nil {
				p.Enabled = *in.Body.Enabled
			}
			if in.Body.NotifyOnFailure != nil {
				p.NotifyOnFailure = *in.Body.NotifyOnFailure
			}
			var row sqlc.CronJob
			err = s.cronChange(ctx, a, func(q *sqlc.Queries) error {
				var err error
				row, err = q.UpdateCronJob(ctx, p)
				return err
			})
			if row.ID == uuid.Nil {
				row = j
			}
			s.auditCron(ctx, a, "cron.update", row, err)
			if err != nil {
				return nil, err
			}
			b, err := s.cronJobBody(ctx, a, row.ID)
			if err != nil {
				return nil, err
			}
			return &jobOut{Body: b}, nil
		})

	del := op("deleteCronJob", http.MethodDelete, "/api/v1/cron/{id}", "Delete a cron job and its run history", tags, false)
	del.DefaultStatus = http.StatusNoContent
	huma.Register(s.api, del, func(ctx context.Context, in *idIn) (*struct{}, error) {
		j, a, _, err := s.loadCronJobFor(ctx, in.ID, true)
		if err != nil {
			return nil, err
		}
		err = s.cronChange(ctx, a, func(q *sqlc.Queries) error { return q.DeleteCronJob(ctx, j.ID) })
		s.auditCron(ctx, a, "cron.delete", j, err)
		return nil, err
	})

	type runsOut struct {
		Body struct {
			Items []cronRunBody `json:"items" doc:"The newest 20 runs, newest first"`
		}
	}
	huma.Register(s.api, op("listCronRuns", http.MethodGet, "/api/v1/cron/{id}/runs", "A cron job's recent runs with their output", tags, false),
		func(ctx context.Context, in *idIn) (*runsOut, error) {
			j, a, owner, err := s.loadCronJobFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			// Read what is new first. If the agent cannot be reached, the
			// runs recorded so far are still shown.
			if err := jobs.CollectCronRuns(ctx, s.Q, s.Agent, jobs.CronTarget{
				JobID: j.ID, Account: agentAccount(a), AccountID: a.ID, OwnerID: owner,
				Command: j.Command, Notify: j.NotifyOnFailure, AccountName: a.Name,
			}); err != nil {
				s.Log.Warn("cron.runs.collect", "account", a.Name, "code", agentclient.ErrorCode(err))
			}
			rows, err := s.Q.ListCronRuns(ctx, j.ID)
			if err != nil {
				return nil, errInternal()
			}
			o := &runsOut{}
			o.Body.Items = make([]cronRunBody, 0, len(rows))
			for _, r := range rows {
				o.Body.Items = append(o.Body.Items, toCronRun(r, true))
			}
			return o, nil
		})
}
