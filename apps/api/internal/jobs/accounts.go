package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Hosting account statuses (hosting_accounts.status).
const (
	AccountProvisioning = "provisioning" // a change is being applied
	AccountActive       = "active"
	AccountSuspended    = "suspended"
	AccountDeleting     = "deleting"
	AccountError        = "error"
)

// Desired states (hosting_accounts.desired_status).
const (
	DesireActive    = "active"
	DesireSuspended = "suspended"
	DesireDeleted   = "deleted"
)

// begin decodes a job task, loads the job row and marks it running.
func (w *Worker) begin(ctx context.Context, t *asynq.Task) (context.Context, sqlc.Job, jobPayload, *Recorder, error) {
	var p jobPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return ctx, sqlc.Job{}, p, nil, fmt.Errorf("%w: %w", asynq.SkipRetry, err)
	}
	job, err := w.Q.GetJob(ctx, p.JobID)
	if err != nil {
		return ctx, job, p, nil, fmt.Errorf("%w: job %s: %w", asynq.SkipRetry, p.JobID, err)
	}
	ctx = reqctx.With(ctx, &reqctx.Info{RequestID: "job-" + job.ID.String()[:8], Principal: &reqctx.Principal{UserID: job.OwnerID}})
	rec := NewRecorder(w.Q, w.Redis, job.ID)
	rec.Start(ctx)
	return ctx, job, p, rec, nil
}

func agentAccount(a sqlc.HostingAccount) agentclient.Account {
	return agentclient.Account{Name: a.Name, UID: uint32(a.LinuxUid)} //nolint:gosec // CHECK constraint keeps it in 20000..59999
}

// applyAccount makes the server match the account's desired_status and
// returns the account's new row (zero value if it was deleted).
func (w *Worker) applyAccount(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) (sqlc.HostingAccount, bool, error) {
	ag := agentAccount(a)
	switch a.DesiredStatus {
	case DesireDeleted:
		// Stop routing the account's domains first (the host list leaves out
		// accounts being deleted), so nothing points at a removed container.
		if err := w.applyEdge(ctx, rec); err != nil && !errors.Is(err, errEdgeOff) {
			return a, false, err
		}
		rec.Log(ctx, "info", "Removing the account's web server container")
		rr, err := w.Agent.RemoveAccountRuntime(ctx, ag)
		if err != nil {
			return a, false, agentFailure(err)
		}
		if rr.GetRemoved() {
			rec.Log(ctx, "info", "✓ Container, network and server config removed")
		}
		if err := w.purgeDatabases(ctx, rec, a); err != nil {
			return a, false, err
		}
		if err := w.purgeDNSZones(ctx, rec, a); err != nil {
			return a, false, err
		}
		if err := w.accountMail(ctx, rec, a); err != nil {
			return a, false, err
		}
		if err := w.removeBackups(ctx, rec, a); err != nil {
			return a, false, err
		}
		rec.Log(ctx, "info", "Removing Linux user %s and its home directory", "h_"+a.Name)
		r, err := w.Agent.DeleteAccount(ctx, ag)
		if err != nil {
			return a, false, agentFailure(err)
		}
		if r.GetRemoved() {
			rec.Log(ctx, "info", "✓ Removed from the server")
		} else {
			rec.Log(ctx, "info", "✓ Nothing left on the server")
		}
		if err := w.Q.DeleteHostingAccount(ctx, a.ID); err != nil {
			return a, false, err
		}
		return sqlc.HostingAccount{}, true, nil

	case DesireActive, DesireSuspended:
		rec.Log(ctx, "info", "Ensuring Linux user %s (uid %d)", "h_"+a.Name, a.LinuxUid)
		r, err := w.Agent.EnsureAccount(ctx, ag)
		if err != nil {
			return a, false, agentFailure(err)
		}
		if r.GetCreated() {
			rec.Log(ctx, "info", "✓ Created user and home directory %s", r.GetHome())
		} else {
			rec.Log(ctx, "info", "✓ User and home directory %s are in place", r.GetHome())
		}
		if err := w.applyDiskLimit(ctx, rec, a); err != nil {
			return a, false, err
		}
		suspend := a.DesiredStatus == DesireSuspended
		if err := w.Agent.SetAccountSuspended(ctx, ag, suspend); err != nil {
			return a, false, agentFailure(err)
		}
		if _, err := w.applyRuntime(ctx, rec, a); err != nil {
			return a, false, err
		}
		if err := w.applyCron(ctx, rec, a); err != nil {
			return a, false, err
		}
		if err := w.accountMail(ctx, rec, a); err != nil {
			return a, false, err
		}
		if err := w.finishSites(ctx, rec, a); err != nil {
			return a, false, err
		}
		switch err := w.applyEdge(ctx, rec); {
		case errors.Is(err, errEdgeOff):
		case err != nil:
			return a, false, err
		default:
			// New certificates usually arrive within seconds; show them in
			// this job's log. Later changes are picked up by the background check.
			if err := w.checkCertificates(ctx, rec, &a.ID, certWait); err != nil {
				return a, false, err
			}
		}
		final := AccountActive
		if suspend {
			final = AccountSuspended
			rec.Log(ctx, "info", "✓ Account suspended")
		}
		a, err = w.Q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{
			ID: a.ID, Status: final, DesiredStatus: a.DesiredStatus, LastError: nil,
		})
		return a, false, err
	}
	return a, false, fmt.Errorf("unknown desired status %q", a.DesiredStatus)
}

// accountLimits is the shape of hosting_accounts.limits. Missing values mean
// the agent's defaults.
type accountLimits struct {
	MemoryMB  uint32 `json:"memory_mb"`
	CPUMillis uint32 `json:"cpu_millis"`
	Pids      uint32 `json:"pids"`
}

// applyRuntime makes the account's container match the database: running
// for an active account, stopped for a suspended one. It reports whether the
// container was (re)created.
func (w *Worker) applyRuntime(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) (bool, error) {
	var lim accountLimits
	if len(a.Limits) > 0 {
		if err := json.Unmarshal(a.Limits, &lim); err != nil {
			return false, fmt.Errorf("account limits: %w", err)
		}
	}
	suspend := a.DesiredStatus == DesireSuspended
	vhosts, err := w.vhosts(ctx, a)
	if err != nil {
		return false, err
	}
	rec.Log(ctx, "info", "Ensuring the web server container (127.0.0.1:%d, %d site(s))", a.ContainerPort, len(vhosts))
	r, err := w.Agent.EnsureAccountRuntime(ctx, agentAccount(a), agentclient.Runtime{
		Port:     uint32(a.ContainerPort), //nolint:gosec // CHECK constraint keeps it in 30000..59999
		MemoryMB: lim.MemoryMB, CPUMillis: lim.CPUMillis, Pids: lim.Pids,
		Vhosts: vhosts, Suspended: suspend,
	})
	if err != nil {
		return false, agentFailure(err)
	}
	state := r.GetState()
	if err := w.Q.SetHostingAccountRuntimeState(ctx, sqlc.SetHostingAccountRuntimeStateParams{ID: a.ID, RuntimeState: &state}); err != nil {
		return false, err
	}
	if r.GetRecreated() {
		rec.Log(ctx, "info", "✓ Container created from %s (%s)", r.GetImage(), state)
	} else {
		rec.Log(ctx, "info", "✓ Container is up to date (%s)", state)
	}
	if !suspend && state != "running" {
		return r.GetRecreated(), fmt.Errorf("container is %s, not running", state)
	}
	return r.GetRecreated(), nil
}

// agentError keeps the agent's stable code, which the UI can translate.
type agentError struct{ code string }

func (e agentError) Error() string { return e.code }

func agentFailure(err error) error { return agentError{code: agentclient.ErrorCode(err)} }

func (w *Worker) accountApply(ctx context.Context, t *asynq.Task) error {
	ctx, job, p, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	a, err := w.Q.GetHostingAccount(ctx, p.AccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		rec.Finish(ctx, errors.New("account no longer exists"))
		return nil
	}
	if err != nil {
		rec.Finish(ctx, err)
		return nil
	}
	rec.Log(ctx, "info", "Applying changes to hosting account %s", a.Name)
	_, deleted, err := w.applyAccount(ctx, rec, a)
	if err != nil {
		msg := err.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
		rec.Log(ctx, "error", "✗ %s", msg)
		_ = w.Q.FailSites(context.WithoutCancel(ctx), a.ID)
		_, _ = w.Q.SetHostingAccountState(context.WithoutCancel(ctx), sqlc.SetHostingAccountStateParams{
			ID: a.ID, Status: AccountError, DesiredStatus: a.DesiredStatus, LastError: &msg,
		})
		link, title := "/settings/hosting-accounts", "Hosting account change failed"
		if p.SiteID != uuid.Nil {
			link, title = "/sites/"+p.SiteID.String(), "Site change failed"
		}
		_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
			UserID: job.OwnerID, Kind: "job", Title: title,
			Body: fmt.Sprintf("Account %s: %s", a.Name, msg), Link: &link,
		})
	}
	rec.Finish(ctx, err)
	result := audit.Success
	if err != nil {
		result = audit.Error
	}
	action := "account.apply"
	if deleted {
		action = "account.delete.finish"
	}
	_ = w.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "hosting_account", TargetID: a.ID.String(), Result: result,
		Metadata: map[string]any{"name": a.Name, "desired": a.DesiredStatus, "job_id": job.ID.String()}})
	return nil
}

// reconcile compares every account in the database with what the agent sees
// on the server. Missing or out-of-date accounts are repaired; accounts on
// the server that the panel does not know are only reported, never removed.
func (w *Worker) reconcile(ctx context.Context, t *asynq.Task) error {
	ctx, job, _, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	err = w.runReconcile(ctx, rec)
	rec.Finish(ctx, err)
	result := audit.Success
	if err != nil {
		result = audit.Error
	}
	_ = w.Audit.Write(ctx, audit.Entry{Action: "system.reconcile.finish", TargetType: "job", TargetID: job.ID.String(), Result: result})
	return nil
}

// purgeDatabases drops every database and database user of an account
// being deleted. It runs after the container is gone, so nothing is
// connected. Without MariaDB configured it only passes when the panel knows
// of no databases or users for the account; otherwise the job fails and can
// be retried, rather than leave data behind.
func (w *Worker) purgeDatabases(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	rec.Log(ctx, "info", "Removing the account's databases and database users")
	res, err := w.Agent.PurgeDatabases(ctx, agentAccount(a))
	if err != nil {
		if agentclient.ErrorCode(err) == "databases_unavailable" {
			n, cerr := w.Q.CountCustomerDatabaseObjects(ctx, a.ID)
			if cerr == nil && n == 0 {
				rec.Log(ctx, "info", "✓ No databases (MariaDB is not configured)")
				return nil
			}
		}
		return agentFailure(err)
	}
	rec.Log(ctx, "info", "✓ Dropped %d database(s) and %d database user(s)", res.GetDatabasesDropped(), res.GetUsersDropped())
	return nil
}

// purgeFiles deletes the account's old trash (7 days) and abandoned
// uploads (24 hours). A failure is only logged: it changes nothing else.
func (w *Worker) purgeFiles(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) {
	res, err := w.Agent.PurgeFiles(ctx, agentAccount(a))
	if err != nil {
		rec.Log(ctx, "warn", "Could not clean up %s's trash and uploads: %s", a.Name, agentclient.ErrorCode(err))
		return
	}
	if n := res.GetTrashDeleted() + res.GetUploadsDeleted(); n > 0 {
		rec.Log(ctx, "info", "Cleaned up %s: %d trash entries, %d abandoned uploads", a.Name, res.GetTrashDeleted(), res.GetUploadsDeleted())
	}
}

func (w *Worker) runReconcile(ctx context.Context, rec *Recorder) error {
	rec.Log(ctx, "info", "Comparing hosting accounts with the server")
	accounts, err := w.Q.ListAllHostingAccounts(ctx)
	if err != nil {
		return err
	}
	onServer, err := w.Agent.ListAccounts(ctx)
	if err != nil {
		return agentFailure(err)
	}
	rec.Progress(ctx, 20)
	seen := map[string]bool{}
	type serverState struct {
		user, home, locked bool
		container          string
	}
	state := map[string]serverState{}
	for _, s := range onServer {
		state[s.GetName()] = serverState{s.GetUserExists(), s.GetHomeExists(), s.GetLocked(), s.GetContainerState()}
	}

	var repaired, failed, skipped int
	for i, a := range accounts {
		seen[a.Name] = true
		st := state[a.Name]
		switch a.Status {
		case AccountActive, AccountSuspended:
			wantLocked := a.Status == AccountSuspended
			if !st.user || !st.home || st.locked != wantLocked {
				rec.Log(ctx, "warn", "Account %s differs from the server (user: %v, home: %v, suspended: %v); repairing",
					a.Name, st.user, st.home, st.locked)
				if _, _, err := w.applyAccount(ctx, rec, a); err != nil {
					rec.Log(ctx, "error", "✗ Could not repair %s: %v", a.Name, err)
					failed++
				} else {
					repaired++
				}
				break
			}
			// The Linux side is fine. The container check is idempotent and
			// cheap, and it also rolls out a rebuilt site image.
			wantRunning := a.Status == AccountActive
			if (st.container == "running") != wantRunning || st.container == "" {
				rec.Log(ctx, "warn", "Account %s: container is %q; repairing", a.Name, st.container)
			}
			if err := w.applyDiskLimit(ctx, rec, a); err != nil {
				rec.Log(ctx, "error", "✗ Could not set %s's disk limit: %v", a.Name, err)
				failed++
			}
			if recreated, err := w.applyRuntime(ctx, rec, a); err != nil {
				rec.Log(ctx, "error", "✗ Could not repair %s's container: %v", a.Name, err)
				failed++
			} else if recreated || (st.container == "running") != wantRunning {
				repaired++
			}
			w.purgeFiles(ctx, rec, a)
		default:
			// provisioning, deleting or error: a job owns it, or an admin must retry it.
			rec.Log(ctx, "info", "Skipping %s (status %s)", a.Name, a.Status)
			skipped++
		}
		if len(accounts) > 0 {
			rec.Progress(ctx, int32(20+70*(i+1)/len(accounts))) //nolint:gosec // 20..90
		}
	}

	// The edge holds every account's routes; send them all again.
	if err := w.applyEdge(ctx, rec); err != nil && !errors.Is(err, errEdgeOff) {
		rec.Log(ctx, "error", "✗ Could not update the edge proxy: %v", err)
		failed++
	}

	var unknown []string
	for name := range state {
		if !seen[name] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	for _, name := range unknown {
		rec.Log(ctx, "warn", "Found h_%s on the server, but the panel has no such account; left unchanged", name)
	}
	rec.Log(ctx, "info", "Checked %d account(s): %d repaired, %d failed, %d skipped, %d unknown on the server",
		len(accounts), repaired, failed, skipped, len(unknown))
	if failed > 0 {
		return fmt.Errorf("%d account(s) could not be repaired", failed)
	}
	return nil
}

// purgeDNSZones removes the account's zones from PowerDNS; the rows go with
// the account.
func (w *Worker) purgeDNSZones(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	names, err := w.Q.ListAccountDNSZoneNames(ctx, a.ID)
	if err != nil || len(names) == 0 {
		return err
	}
	if w.DNS == nil {
		return errors.New("the account has DNS zones but DNS hosting is off; turn it on to remove them")
	}
	for _, n := range names {
		if err := w.DNS.Delete(ctx, n); err != nil {
			return err
		}
	}
	rec.Log(ctx, "info", "✓ Removed %d DNS zone(s)", len(names))
	return nil
}
