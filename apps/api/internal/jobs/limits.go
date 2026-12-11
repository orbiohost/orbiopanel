package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/limits"
)

// TypeLimitsApply brings an account's, or a package's accounts', disk limit,
// memory and CPU on the server in line with the database.
const TypeLimitsApply = "account:limits"

// LimitsBusyWait is how long the job waits for an account that another
// change holds; a variable for tests.
var LimitsBusyWait = 3 * time.Minute

// EnqueueAccountLimits queues applying one account's limits.
func (c *Client) EnqueueAccountLimits(ctx context.Context, owner, accountID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeLimitsApply, jobPayload{AccountID: accountID}, time.Hour)
}

// EnqueuePackageLimits queues applying the limits of every account of a package.
func (c *Client) EnqueuePackageLimits(ctx context.Context, owner, packageID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeLimitsApply, jobPayload{PackageID: packageID}, time.Hour)
}

// applyDiskLimit hands the account's disk limit to the kernel, where the
// server's file system can enforce one.
func (w *Worker) applyDiskLimit(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	mb := limits.Parse(a.Limits).Disk()
	enforced, err := w.Agent.SetDiskLimit(ctx, agentAccount(a), uint64(mb)) //nolint:gosec // never negative
	switch {
	case err != nil:
		return agentFailure(err)
	case enforced && mb > 0:
		rec.Log(ctx, "info", "✓ Disk limit: %d MB", mb)
	case mb > 0:
		rec.Log(ctx, "warn", "Disk limit: %d MB, only measured; the server's file system has no quotas", mb)
	}
	return nil
}

// claimForLimits marks the account busy. ok is false when there is nothing to
// do for it; busy when another change holds it.
func (w *Worker) claimForLimits(ctx context.Context, rec *Recorder, id uuid.UUID) (a sqlc.HostingAccount, ok, busy bool, err error) {
	a, err = w.Q.GetHostingAccount(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, false, nil
	} else if err != nil {
		return a, false, false, err
	}
	switch a.Status {
	case AccountActive, AccountSuspended:
	case AccountError:
		rec.Log(ctx, "warn", "Skipping %s: its last change failed. Retrying that also applies the limits", a.Name)
		return a, false, false, nil
	case AccountDeleting:
		return a, false, false, nil
	default:
		return a, false, true, nil
	}
	a, err = w.Q.TransitionHostingAccount(ctx, sqlc.TransitionHostingAccountParams{
		ID: id, Status: AccountProvisioning, DesiredStatus: a.DesiredStatus, FromStatuses: []string{a.Status},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, true, nil
	}
	return a, err == nil, false, err
}

func (w *Worker) applyLimits(ctx context.Context, rec *Recorder, a sqlc.HostingAccount) error {
	rec.Log(ctx, "info", "Applying the limits of %s", a.Name)
	final, lastErr := AccountActive, (*string)(nil)
	if a.DesiredStatus == DesireSuspended {
		final = AccountSuspended
	}
	err := w.applyDiskLimit(ctx, rec, a)
	if err == nil {
		_, err = w.applyRuntime(ctx, rec, a)
	}
	if err != nil {
		msg := sanitizeLine(err.Error())
		final, lastErr = AccountError, &msg
		rec.Log(ctx, "error", "✗ %s: %s", a.Name, msg)
	}
	_, serr := w.Q.SetHostingAccountState(context.WithoutCancel(ctx), sqlc.SetHostingAccountStateParams{
		ID: a.ID, Status: final, DesiredStatus: a.DesiredStatus, LastError: lastErr,
	})
	return errors.Join(err, serr)
}

func (w *Worker) runLimits(ctx context.Context, rec *Recorder, todo []uuid.UUID) error {
	total, done, failed := len(todo), 0, 0
	deadline := time.Now().Add(LimitsBusyWait)
	for len(todo) > 0 {
		var later []uuid.UUID
		for _, id := range todo {
			a, ok, busy, err := w.claimForLimits(ctx, rec, id)
			if err != nil {
				return err
			}
			if busy {
				later = append(later, id)
				continue
			}
			if ok {
				if w.applyLimits(ctx, rec, a) != nil {
					failed++
				}
				deadline = time.Now().Add(LimitsBusyWait)
			}
			done++
			rec.Progress(ctx, int32(95*done/total)) //nolint:gosec // 0..95
		}
		if todo = later; len(todo) == 0 {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d account(s) are still busy with another change; use \"Check against server\" later", len(todo))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d account(s) could not be changed", failed)
	}
	return nil
}

func (w *Worker) limitsApply(ctx context.Context, t *asynq.Task) error {
	ctx, _, p, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	todo, target, id := []uuid.UUID{p.AccountID}, "hosting_account", p.AccountID
	if p.PackageID != uuid.Nil {
		target, id = "package", p.PackageID
		todo, err = w.Q.ListPackageAccountIDs(ctx, &p.PackageID)
	}
	if err == nil {
		err = w.runLimits(ctx, rec, todo)
	}
	rec.Finish(ctx, err)
	result := audit.Success
	if err != nil {
		result = audit.Error
	}
	_ = w.Audit.Write(ctx, audit.Entry{Action: "account.limits.finish", TargetType: target, TargetID: id.String(), Result: result,
		Metadata: map[string]any{"accounts": len(todo), "job_id": p.JobID.String()}})
	return nil
}
