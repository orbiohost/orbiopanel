package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// dbJobTimeout bounds one export or import (the agent allows 6 h).
const dbJobTimeout = 6 * time.Hour

// dbJob runs a database export or import for the job's owner.
func (w *Worker) dbJob(ctx context.Context, t *asynq.Task) error {
	ctx, job, p, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	export := t.Type() == TypeDbExport
	action := "db.import.finish"
	if export {
		action = "db.export.finish"
	}
	d, a, err := w.loadDb(ctx, p.AccountID, p.DatabaseID)
	if err == nil {
		if export {
			err = w.runExport(ctx, rec, a, d, p.Path)
		} else {
			err = w.runImport(ctx, rec, a, d, p.Path)
		}
	}
	rec.Finish(ctx, err)

	if d.Name == "" {
		d.Name = "a database"
	}
	verb := "Import into"
	if export {
		verb = "Export of"
	}
	title, result := verb+" "+d.Name+" finished", audit.Success
	if err != nil {
		title, result = verb+" "+d.Name+" failed", audit.Error
	}
	link := "/databases?account=" + p.AccountID.String()
	_ = w.Q.CreateNotification(context.WithoutCancel(ctx), sqlc.CreateNotificationParams{
		UserID: job.OwnerID, Kind: "job", Title: title, Body: p.Path, Link: &link,
	})
	meta := map[string]any{"database": d.Name, "path": p.Path, "job_id": job.ID.String()}
	if err != nil {
		meta["error"] = err.Error()
	}
	_ = w.Audit.Write(context.WithoutCancel(ctx), audit.Entry{Action: action, TargetType: "customer_database", TargetID: p.DatabaseID.String(), Result: result, Metadata: meta})
	return nil
}

func (w *Worker) loadDb(ctx context.Context, accountID, databaseID uuid.UUID) (sqlc.CustomerDatabase, sqlc.HostingAccount, error) {
	d, err := w.Q.GetCustomerDatabase(ctx, databaseID)
	if err != nil || d.AccountID != accountID {
		return d, sqlc.HostingAccount{}, errors.New("the database no longer exists")
	}
	a, err := w.Q.GetHostingAccount(ctx, accountID)
	if err != nil {
		return d, a, errors.New("the hosting account no longer exists")
	}
	if a.Status != AccountActive {
		return d, a, fmt.Errorf("the hosting account is %s", a.Status)
	}
	return d, a, nil
}

func shortName(a sqlc.HostingAccount, full string) string {
	return strings.TrimPrefix(full, a.Name+"_")
}

func (w *Worker) runExport(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, d sqlc.CustomerDatabase, path string) error {
	rec.Log(ctx, "info", "Exporting %s to %s", d.Name, path)
	rec.Progress(ctx, 10)
	res, err := w.Agent.ExportDatabase(ctx, agentAccount(a), shortName(a, d.Name), path)
	if err != nil {
		return agentFailure(err)
	}
	rec.Log(ctx, "info", "✓ Saved %s (%d bytes). Download it from the file manager.", path, res.GetInfo().GetSize())
	return nil
}

func (w *Worker) runImport(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, d sqlc.CustomerDatabase, path string) error {
	rec.Log(ctx, "info", "Importing %s into %s", path, d.Name)
	rec.Progress(ctx, 10)
	res, err := w.Agent.ImportDatabase(ctx, agentAccount(a), shortName(a, d.Name), path)
	if err != nil {
		return agentFailure(err)
	}
	if !res.GetOk() {
		rec.Log(ctx, "error", "✗ %s", res.GetError())
		return errors.New("the file has an error; statements before it were applied")
	}
	rec.Log(ctx, "info", "✓ Imported %d bytes of SQL", res.GetBytesRead())
	// The size changed; the list refreshes it from the agent on next view.
	if info, err := w.Agent.ListDatabases(ctx, agentAccount(a)); err == nil {
		for _, x := range info.GetDatabases() {
			if x.GetName() == shortName(a, d.Name) {
				_ = w.Q.SetCustomerDatabaseSize(ctx, sqlc.SetCustomerDatabaseSizeParams{ID: d.ID, SizeBytes: int64(min(x.GetSizeBytes(), 1<<62))}) //nolint:gosec // capped
			}
		}
	} else {
		rec.Log(ctx, "warn", "Could not measure the new size: %s", agentclient.ErrorCode(err))
	}
	return nil
}
