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
	"github.com/orbiopanel/orbiopanel/apps/api/internal/gitkeys"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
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
	AppID     uuid.UUID  `json:"app_id"`
	Name      string     `json:"name,omitempty"`
	Commit    string     `json:"commit,omitempty"`
	ReleaseID *uuid.UUID `json:"release_id,omitempty"` // start this kept release, no build
	Mode      string     `json:"mode,omitempty"`       // ModeRollback or ModeRestart with ReleaseID
}

// Ways to start a kept release.
const (
	ModeRollback = "rollback"
	ModeRestart  = "restart"
)

// EnqueueAppDeploy queues a deploy of the app's branch (or one commit on
// it). The caller has already marked the app deploying.
func (c *Client) EnqueueAppDeploy(ctx context.Context, owner, accountID, appID uuid.UUID, commit string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAppDeploy, jobPayload{AccountID: accountID, App: &appPayload{AppID: appID, Commit: commit}}, appDeployTimeout)
}

// EnqueueAppSwitch queues starting a kept release again: a rollback, or a
// restart of the live release after its environment changed. The caller
// has already marked the app deploying.
func (c *Client) EnqueueAppSwitch(ctx context.Context, owner, accountID, appID, releaseID uuid.UUID, mode string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeAppDeploy, jobPayload{AccountID: accountID, App: &appPayload{AppID: appID, ReleaseID: &releaseID, Mode: mode}}, appJobTimeout)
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
	"clone_failed":           "Could not clone the repository. Check that the URL and branch are right, and that the repository is public or has the app's deploy key.",
	"deploy_key_required":    "This repository URL uses SSH: create the app's deploy key and add it to the repository first.",
	"build_failed":           "The build command failed; its output is above.",
	"release_command_failed": "The release command failed; its output is above. The previous release keeps serving.",
	"build_timeout":          "The build took longer than 15 minutes and was stopped.",
	"build_busy":             "Another build of this hosting account is running; deploy again when it has finished.",
	"apps_unavailable":       "Apps are not set up on this server (the agent has no app image).",
	"runtime_image_missing":  "The app image is missing on this server; ask the administrator to build it (make images).",
	"release_missing":        "The release's folder is gone from the server (removed by hand or pruned); deploy again instead.",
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
	rel, err := w.runAppDeploy(ctx, rec, job, a, app, p.App)
	rec.Finish(ctx, err)

	verb := map[string]string{ModeRollback: "rolled back", ModeRestart: "restarted"}[p.App.Mode]
	noun := map[string]string{ModeRollback: "Rollback", ModeRestart: "Restart"}[p.App.Mode]
	if verb == "" {
		verb, noun = "deployed", "Deploy"
	}
	title, result := fmt.Sprintf("App %s %s", app.Name, verb), audit.Success
	meta := map[string]any{"account": a.Name, "app": app.Name, "job_id": job.ID.String()}
	if p.App.Mode != "" {
		meta["mode"] = p.App.Mode
	}
	if rel.ID != uuid.Nil {
		meta["release"] = rel.Number
		title = fmt.Sprintf("App %s %s: release %d", app.Name, verb, rel.Number)
	}
	if err != nil {
		title, result = fmt.Sprintf("%s of %s failed", noun, app.Name), audit.Error
		meta["error"] = err.Error()
	}
	link := "/apps/" + app.ID.String() + "?job=" + job.ID.String()
	_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: job.OwnerID, Kind: "job", Title: title, Body: app.GitUrl + " (" + app.GitBranch + ")", Link: &link,
	})
	_ = w.Audit.Write(ctx, audit.Entry{Action: "app.deploy.finish", TargetType: "app", TargetID: app.ID.String(), Result: result, Metadata: meta})
	return nil
}

// AppEnvAAD binds a sealed environment value to its app and name.
func AppEnvAAD(appID uuid.UUID, name string) string { return "app_env:" + appID.String() + ":" + name }

// appEnv opens the app's environment variables (P2-D8).
func (w *Worker) appEnv(ctx context.Context, appID uuid.UUID) (map[string]string, error) {
	rows, err := w.Q.ListAppEnvSealed(ctx, appID)
	if err != nil {
		return nil, err
	}
	env := make(map[string]string, len(rows))
	for _, r := range rows {
		if w.Keys == nil {
			return nil, errors.New("no keyring to open the app's environment variables")
		}
		v, err := w.Keys.Open(r.ValueSealed, AppEnvAAD(appID, r.Name))
		if err != nil {
			return nil, fmt.Errorf("could not open environment variable %s", r.Name)
		}
		env[r.Name] = string(v)
	}
	return env, nil
}

// runAppDeploy builds a new release (or, for a rollback or restart, takes
// a kept one), starts it next to the live one and switches the app's
// domains to it once it is healthy (P2-D3, P2-D4). Any failure leaves the
// live release serving.
func (w *Worker) runAppDeploy(ctx context.Context, rec *Recorder, job sqlc.Job, a sqlc.HostingAccount, app sqlc.App, p *appPayload) (sqlc.AppRelease, error) {
	bg := context.WithoutCancel(ctx)
	var rel sqlc.AppRelease
	built := false // a release this job made, which a failure marks failed
	fail := func(err error) (sqlc.AppRelease, error) {
		code := err.Error()
		if msg, ok := deployMessages[code]; ok {
			rec.Log(ctx, "error", "✗ %s", msg)
		} else {
			rec.Log(ctx, "error", "✗ %s", code)
		}
		if built {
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
	env, err := w.appEnv(ctx, app.ID)
	if err != nil {
		return fail(err)
	}
	ag := AgentApp(a, app)

	if p.ReleaseID != nil {
		rel, err = w.Q.GetAppReleaseFor(ctx, sqlc.GetAppReleaseForParams{ID: *p.ReleaseID, AppID: app.ID})
		if err != nil {
			return fail(errors.New("the release no longer exists"))
		}
		if rel.Status != "live" && rel.Status != "retired" && rel.Status != "ready" {
			return fail(fmt.Errorf("release %d is %s and cannot be started again", rel.Number, rel.Status))
		}
		if p.Mode == ModeRestart {
			rec.Log(ctx, "info", "Restarting %s release %d with the current environment variables", app.Name, rel.Number)
		} else {
			rec.Log(ctx, "info", "Rolling %s back to release %d (%s %s); nothing is rebuilt", app.Name, rel.Number, shortSHA(deref(rel.CommitSha)), rel.CommitMessage)
		}
		rec.Progress(ctx, 30)
	} else {
		jobID := job.ID
		rel, err = w.Q.CreateAppRelease(ctx, sqlc.CreateAppReleaseParams{AppID: app.ID, JobID: &jobID})
		if err != nil {
			return fail(err)
		}
		built = true
		rec.Log(ctx, "info", "Deploying %s release %d from %s (branch %s)", app.Name, rel.Number, app.GitUrl, app.GitBranch)
		rec.Progress(ctx, 5)

		// 1. Build. An SSH URL clones with the app's deploy key and the
		// Git server's pinned host key (P2-D5).
		var deployKey []byte
		hostKey := ""
		if validate.IsSSHGitURL(app.GitUrl) {
			if app.DeployKeySealed == nil {
				return fail(errors.New("deploy_key_required"))
			}
			if deployKey, err = w.Keys.Open(app.DeployKeySealed, gitkeys.DeployKeyAAD(app.ID)); err != nil {
				return fail(err)
			}
			if app.GitHostKey != nil {
				hostKey = *app.GitHostKey
			}
		}
		lines := 0
		res, err := w.Agent.BuildRelease(ctx, ag, agentclient.Build{
			ReleaseID: rel.ID.String(), Runtime: app.Runtime, RuntimeVersion: app.RuntimeVersion,
			GitURL: app.GitUrl, GitBranch: app.GitBranch, Commit: p.Commit,
			BuildCmd: app.BuildCmd, ReleaseCmd: app.ReleaseCmd, Env: env,
			DeployKey: deployKey, GitHostKey: hostKey,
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
		if seen := res.GetGitHostKey(); seen != "" && hostKey == "" {
			// Only for this URL: a change since the build started wins.
			if err := w.Q.PinAppGitHostKey(ctx, sqlc.PinAppGitHostKeyParams{ID: app.ID, HostKey: &seen, GitUrl: app.GitUrl}); err != nil {
				return fail(err)
			}
			fp, _ := gitkeys.Fingerprint(seen)
			rec.Log(ctx, "info", "Pinned the Git server's host key %s; later deploys accept only this key", fp)
		}
		sha := res.GetCommitSha()
		rel.CommitSha, rel.CommitMessage = &sha, res.GetCommitMessage()
		if err := w.Q.SetReleaseBuilt(ctx, sqlc.SetReleaseBuiltParams{ID: rel.ID, CommitSha: &sha, CommitMessage: rel.CommitMessage}); err != nil {
			return fail(err)
		}
		rec.Log(ctx, "info", "✓ Release %d built from %s", rel.Number, shortSHA(sha))
		rec.Progress(ctx, 60)
	}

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
	// The health check asks as the app's first domain, so an app that
	// accepts only its own names (Django's ALLOWED_HOSTS) passes it.
	healthHost := ""
	if ds, err := w.Q.ListAppDomains(ctx, &app.ID); err == nil && len(ds) > 0 {
		healthHost = ds[0].Name
	}
	checked := app.HealthPath
	if healthHost != "" {
		checked = healthHost + app.HealthPath
	}
	rec.Log(ctx, "info", "Starting release %d on 127.0.0.1:%d and checking %s", rel.Number, port, checked)
	st, err := w.Agent.StartAppRelease(ctx, ag, agentclient.Start{
		ReleaseID: rel.ID.String(), Runtime: app.Runtime, RuntimeVersion: app.RuntimeVersion,
		StartCmd: app.StartCmd, HealthPath: app.HealthPath, HealthHost: healthHost, Port: uint32(port), //nolint:gosec // CHECK keeps it in 30000..59999
		MemoryMB: lim.MemoryMB, CPUMillis: lim.CPUMillis, Pids: lim.Pids, Env: env,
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
		// Back to the live release alone.
		if app.CurrentReleaseID != nil && live != 0 {
			_, _ = w.Agent.StopApp(bg, ag, app.CurrentReleaseID.String(), uint32(live)) //nolint:gosec // a port
		}
		return fail(err)
	}
	if err := w.routeApp(ctx, rec, a, app); err != nil {
		return rel, err // the release is live; only the routing is behind
	}

	// 4. The old container stops only after the edge points at the new one.
	if n, err := w.Agent.StopApp(ctx, ag, rel.ID.String(), uint32(port)); err != nil { //nolint:gosec // a port
		rec.Log(ctx, "warn", "Could not stop the previous release (%s); it is stopped on the next deploy", agentclient.ErrorCode(err))
	} else if n > 0 {
		rec.Log(ctx, "info", "✓ Previous release stopped")
	}
	rec.Progress(ctx, 90)
	w.pruneReleases(ctx, rec, ag, app)
	rec.Log(ctx, "info", "✓ %s is live: release %d, %s %s", app.Name, rel.Number, shortSHA(deref(rel.CommitSha)), rel.CommitMessage)
	return rel, nil
}

// pruneReleases removes the folders of all but the newest kept releases
// (P2-D4). A failure only leaves more on disk until the next deploy.
func (w *Worker) pruneReleases(ctx context.Context, rec *Recorder, ag agentclient.App, app sqlc.App) {
	keep, err := w.Q.KeptReleaseIDs(ctx, app.ID)
	if err != nil {
		rec.Log(ctx, "warn", "Could not list the releases to keep; old releases are removed on the next deploy")
		return
	}
	ids := make([]string, len(keep))
	for i, k := range keep {
		ids[i] = k.String()
	}
	n, err := w.Agent.PruneReleases(ctx, ag, ids)
	if err != nil {
		rec.Log(ctx, "warn", "Could not remove old releases (%s); they are removed on the next deploy", agentclient.ErrorCode(err))
		return
	}
	if err := w.Q.MarkReleasesPruned(ctx, sqlc.MarkReleasesPrunedParams{AppID: app.ID, Keep: keep}); err != nil {
		rec.Log(ctx, "warn", "Could not mark old releases removed")
		return
	}
	if n > 0 {
		rec.Log(ctx, "info", "✓ Removed %d old release folder(s); the newest %d are kept for rollback", n, len(keep))
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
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
