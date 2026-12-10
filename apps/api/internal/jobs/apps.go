package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// App jobs (PLAN §15, Phase 2a).
const (
	// TypeAppDeploy builds a commit and switches the app to it.
	TypeAppDeploy = "app:deploy"
	// TypeAppEdge brings the edge in line after an app's domains changed.
	TypeAppEdge = "app:edge"
	// TypeAppRemove removes a deleted app's containers and folder.
	TypeAppRemove = "app:remove"

	appDeployTimeout = 30 * time.Minute
	appJobTimeout    = 15 * time.Minute
)

// App statuses.
const (
	AppNew       = "new"
	AppDeploying = "deploying"
	AppRunning   = "running"
	AppFailed    = "failed"
)

// appPayload is the app part of a job payload.
type appPayload struct {
	AppID  uuid.UUID `json:"app_id"`
	Name   string    `json:"name,omitempty"`
	Commit string    `json:"commit,omitempty"`
}

// EnqueueAppDeploy queues a deploy of the app's branch (or one commit on
// it). The caller has already marked the app deploying.
func (c *Client) EnqueueAppDeploy(ctx context.Context, owner, accountID, appID uuid.UUID, commit string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAppDeploy, jobPayload{AccountID: accountID, App: &appPayload{AppID: appID, Commit: commit}}, appDeployTimeout)
}

// EnqueueAppEdge queues routing an app's domains (and their certificates).
func (c *Client) EnqueueAppEdge(ctx context.Context, owner, accountID, appID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAppEdge, jobPayload{AccountID: accountID, App: &appPayload{AppID: appID}}, appJobTimeout)
}

// EnqueueAppRemove queues removing a deleted app from the server.
func (c *Client) EnqueueAppRemove(ctx context.Context, owner, accountID, appID uuid.UUID, name string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAppRemove, jobPayload{AccountID: accountID, App: &appPayload{AppID: appID, Name: name}}, appJobTimeout)
}

// AgentApp names an app to the agent.
func AgentApp(a sqlc.HostingAccount, app sqlc.App) agentclient.App {
	return agentclient.App{Account: agentAccount(a), ID: app.ID.String(), Name: app.Name}
}

// appLimits are the app's own limits, else the account's (P2-D11).
func appLimits(a sqlc.HostingAccount, app sqlc.App) accountLimits {
	var lim accountLimits
	if len(a.Limits) > 0 {
		_ = json.Unmarshal(a.Limits, &lim)
	}
	var own accountLimits
	if len(app.Limits) > 0 && json.Unmarshal(app.Limits, &own) == nil {
		if own.MemoryMB > 0 {
			lim.MemoryMB = own.MemoryMB
		}
		if own.CPUMillis > 0 {
			lim.CPUMillis = own.CPUMillis
		}
		if own.Pids > 0 {
			lim.Pids = own.Pids
		}
	}
	return lim
}

// deployMessages turn agent error codes into lines the customer can act on.
var deployMessages = map[string]string{
	"clone_failed":           "Could not clone the repository. Check that the URL and branch are right and that the repository is public.",
	"build_failed":           "The build command failed; its output is above.",
	"release_command_failed": "The release command failed; its output is above. The previous release keeps serving.",
	"build_timeout":          "The build took longer than 15 minutes and was stopped.",
	"build_busy":             "Another build of this hosting account is running; deploy again when it has finished.",
	"apps_unavailable":       "Apps are not set up on this server (the agent has no app image).",
	"runtime_image_missing":  "The app image is missing on this server; ask the administrator to build it (make images).",
}

func (w *Worker) appJob(ctx context.Context, t *asynq.Task) error {
	ctx, job, p, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	if p.App == nil {
		rec.Finish(ctx, errors.New("no app in the job"))
		return nil
	}
	a, err := w.Q.GetHostingAccount(ctx, p.AccountID)
	if err != nil {
		rec.Finish(ctx, errors.New("the hosting account no longer exists"))
		return nil //nolint:nilerr // recorded on the job; an app job is never retried
	}
	switch t.Type() {
	case TypeAppRemove:
		err = w.runAppRemove(ctx, rec, a, p.App)
		rec.Finish(ctx, err)
		return nil
	case TypeAppEdge:
		app, lerr := w.Q.GetApp(ctx, p.App.AppID)
		if lerr != nil || app.AccountID != a.ID {
			rec.Finish(ctx, errors.New("the app no longer exists"))
			return nil //nolint:nilerr // recorded on the job
		}
		err = w.runAppEdge(ctx, rec, a, app)
		rec.Finish(ctx, err)
		return nil
	}
	app, err := w.Q.GetApp(ctx, p.App.AppID)
	if err != nil || app.AccountID != a.ID {
		rec.Finish(ctx, errors.New("the app no longer exists"))
		return nil //nolint:nilerr // recorded on the job
	}
	rel, err := w.runAppDeploy(ctx, rec, job, a, app, p.App.Commit)
	rec.Finish(ctx, err)

	title, result := fmt.Sprintf("App %s deployed", app.Name), audit.Success
	meta := map[string]any{"account": a.Name, "app": app.Name, "job_id": job.ID.String()}
	if rel.ID != uuid.Nil {
		meta["release"] = rel.Number
	}
	if err != nil {
		title, result = fmt.Sprintf("Deploy of %s failed", app.Name), audit.Error
		meta["error"] = err.Error()
	}
	link := "/apps/" + app.ID.String() + "?job=" + job.ID.String()
	_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: job.OwnerID, Kind: "job", Title: title, Body: app.GitUrl + " (" + app.GitBranch + ")", Link: &link,
	})
	_ = w.Audit.Write(ctx, audit.Entry{Action: "app.deploy.finish", TargetType: "app", TargetID: app.ID.String(), Result: result, Metadata: meta})
	return nil
}

// runAppDeploy builds a new release, starts it next to the live one and
// switches the app's domains to it once it is healthy (P2-D3, P2-D4). Any
// failure leaves the live release serving.
func (w *Worker) runAppDeploy(ctx context.Context, rec *Recorder, job sqlc.Job, a sqlc.HostingAccount, app sqlc.App, commit string) (sqlc.AppRelease, error) {
	bg := context.WithoutCancel(ctx)
	var rel sqlc.AppRelease
	fail := func(err error) (sqlc.AppRelease, error) {
		code := err.Error()
		if msg, ok := deployMessages[code]; ok {
			rec.Log(ctx, "error", "✗ %s", msg)
		} else {
			rec.Log(ctx, "error", "✗ %s", code)
		}
		if rel.ID != uuid.Nil {
			e := code
			if len(e) > 500 {
				e = e[:500]
			}
			_ = w.Q.FailRelease(bg, sqlc.FailReleaseParams{ID: rel.ID, Error: &e})
		}
		_ = w.Q.SetAppStatus(bg, sqlc.SetAppStatusParams{ID: app.ID, Status: AppFailed})
		return rel, err
	}
	if a.Status == AccountSuspended || a.Status == AccountDeleting || a.DesiredStatus != DesireActive {
		return fail(fmt.Errorf("the hosting account is %s", a.Status))
	}
	if a.RuntimeState == nil {
		// The account's network and passwd files come from its first apply.
		return fail(errors.New("the hosting account has not been set up on the server yet"))
	}
	jobID := job.ID
	rel, err := w.Q.CreateAppRelease(ctx, sqlc.CreateAppReleaseParams{AppID: app.ID, JobID: &jobID})
	if err != nil {
		return fail(err)
	}
	ag := AgentApp(a, app)
	rec.Log(ctx, "info", "Deploying %s release %d from %s (branch %s)", app.Name, rel.Number, app.GitUrl, app.GitBranch)
	rec.Progress(ctx, 5)

	// 1. Build.
	lines := 0
	res, err := w.Agent.BuildRelease(ctx, ag, agentclient.Build{
		ReleaseID: rel.ID.String(), Runtime: app.Runtime, RuntimeVersion: app.RuntimeVersion,
		GitURL: app.GitUrl, GitBranch: app.GitBranch, Commit: commit,
		BuildCmd: app.BuildCmd, ReleaseCmd: app.ReleaseCmd,
	}, func(l *agentv1.BuildLine) {
		level := "info"
		if l.GetStderr() {
			level = "warn"
		}
		rec.Log(ctx, level, "%s%s", stepPrefix(l.GetStep()), l.GetText())
		lines++
		if lines%50 == 0 {
			rec.Progress(ctx, int32(min(5+lines/50, 55))) //nolint:gosec // bounded by min
		}
	})
	if err != nil {
		return fail(agentFailure(err))
	}
	msg, sha := res.GetCommitMessage(), res.GetCommitSha()
	if err := w.Q.SetReleaseBuilt(ctx, sqlc.SetReleaseBuiltParams{ID: rel.ID, CommitSha: &sha, CommitMessage: msg}); err != nil {
		return fail(err)
	}
	rec.Log(ctx, "info", "✓ Release %d built from %s", rel.Number, shortSHA(res.GetCommitSha()))
	rec.Progress(ctx, 60)

	// 2. Start next to the live release, on the app's other port.
	live, err := w.Q.LiveReleasePort(ctx, app.ID)
	if err != nil {
		return fail(err)
	}
	port := app.PortA
	if live == app.PortA {
		port = app.PortB
	}
	lim := appLimits(a, app)
	rec.Log(ctx, "info", "Starting release %d on 127.0.0.1:%d and checking %s", rel.Number, port, app.HealthPath)
	st, err := w.Agent.StartAppRelease(ctx, ag, agentclient.Start{
		ReleaseID: rel.ID.String(), Runtime: app.Runtime, RuntimeVersion: app.RuntimeVersion,
		StartCmd: app.StartCmd, HealthPath: app.HealthPath, Port: uint32(port), //nolint:gosec // CHECK keeps it in 30000..59999
		MemoryMB: lim.MemoryMB, CPUMillis: lim.CPUMillis, Pids: lim.Pids,
	})
	if err != nil {
		return fail(agentFailure(err))
	}
	if !st.GetHealthy() {
		for _, l := range st.GetLogTail() {
			rec.Log(ctx, "warn", "[app] %s", l)
		}
		why := map[string]string{
			"exited":  "the app exited",
			"timeout": "it did not answer within 60 seconds (does it listen on $PORT?)",
		}[st.GetReason()]
		if why == "" {
			why = "it answered " + st.GetReason()
		}
		rec.Log(ctx, "error", "✗ Health check of %s failed: %s. The previous release keeps serving.", app.HealthPath, why)
		return fail(errors.New("health_check_failed"))
	}
	rec.Log(ctx, "info", "✓ Release %d is healthy", rel.Number)
	rec.Progress(ctx, 80)

	// 3. Switch: the release is live in the database, then on the edge.
	err = pgx.BeginFunc(ctx, w.Pool, func(tx pgx.Tx) error {
		q := w.Q.WithTx(tx)
		if err := q.RetireLiveReleases(ctx, app.ID); err != nil {
			return err
		}
		if err := q.MakeReleaseLive(ctx, sqlc.MakeReleaseLiveParams{ID: rel.ID, Port: &port}); err != nil {
			return err
		}
		return q.SetAppLive(ctx, sqlc.SetAppLiveParams{ID: app.ID, ReleaseID: &rel.ID})
	})
	if err != nil {
		_, _ = w.Agent.StopApp(bg, ag, previousOr(app, ""))
		return fail(err)
	}
	if err := w.routeApp(ctx, rec, a, app); err != nil {
		return rel, err // the release is live; only the routing is behind
	}

	// 4. The old release stops only after the edge points at the new one.
	if n, err := w.Agent.StopApp(ctx, ag, rel.ID.String()); err != nil {
		rec.Log(ctx, "warn", "Could not stop the previous release (%s); it is stopped on the next deploy", agentclient.ErrorCode(err))
	} else if n > 0 {
		rec.Log(ctx, "info", "✓ Previous release stopped")
	}
	rec.Log(ctx, "info", "✓ %s is live: release %d, %s %s", app.Name, rel.Number, shortSHA(res.GetCommitSha()), msg)
	return rel, nil
}

// previousOr returns the app's current release id, or def.
func previousOr(app sqlc.App, def string) string {
	if app.CurrentReleaseID != nil {
		return app.CurrentReleaseID.String()
	}
	return def
}

func stepPrefix(s agentv1.BuildStep) string {
	switch s {
	case agentv1.BuildStep_BUILD_STEP_CLONE:
		return "[git] "
	case agentv1.BuildStep_BUILD_STEP_BUILD:
		return "[build] "
	case agentv1.BuildStep_BUILD_STEP_RELEASE:
		return "[release] "
	}
	return ""
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// routeApp checks the app's new domains, sends the edge every host, and
// requests certificates for domains whose DNS points here.
func (w *Worker) routeApp(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, app sqlc.App) error {
	ds, err := w.Q.ListUncheckedAppDomains(ctx, &app.ID)
	if err != nil {
		return err
	}
	for _, d := range ds {
		w.checkDomain(ctx, rec, d.ID, d.Name)
	}
	if err := w.applyEdge(ctx, rec); err != nil && !errors.Is(err, errEdgeOff) {
		return err
	}
	requested, err := w.Q.RequestACMECertificates(ctx, a.ID)
	if err != nil {
		return err
	}
	if len(requested) > 0 {
		rec.Log(ctx, "info", "Requesting HTTPS certificates for %d domain(s)", len(requested))
		if err := w.applyEdge(ctx, rec); err != nil && !errors.Is(err, errEdgeOff) {
			return err
		}
	}
	return nil
}

func (w *Worker) runAppEdge(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, app sqlc.App) error {
	rec.Log(ctx, "info", "Updating the routes of app %s", app.Name)
	if app.CurrentReleaseID == nil {
		rec.Log(ctx, "info", "The app has not been deployed yet: its domains answer 503 until the first deploy")
	}
	return w.routeApp(ctx, rec, a, app)
}

func (w *Worker) runAppRemove(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, p *appPayload) error {
	rec.Log(ctx, "info", "Removing app %s from the server", p.Name)
	// The row and its domains are gone already: the edge drops them first.
	if err := w.applyEdge(ctx, rec); err != nil && !errors.Is(err, errEdgeOff) {
		return err
	}
	removed, err := w.Agent.RemoveApp(ctx, agentclient.App{Account: agentAccount(a), ID: p.AppID.String(), Name: p.Name})
	if err != nil {
		code := agentclient.ErrorCode(err)
		if code == "apps_unavailable" {
			rec.Log(ctx, "info", "Apps are not set up on this server; nothing to remove")
			return nil
		}
		return agentError{code: code}
	}
	if removed {
		rec.Log(ctx, "info", "✓ Containers and apps/%s removed", p.Name)
	} else {
		rec.Log(ctx, "info", "✓ Nothing was left on the server")
	}
	return nil
}

// DeployError is how a failed deploy shows in its release row.
func DeployError(code string) string {
	if msg, ok := deployMessages[code]; ok {
		return msg
	}
	return strings.ReplaceAll(code, "_", " ")
}
