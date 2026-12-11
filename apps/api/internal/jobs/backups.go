package jobs

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/crypto"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// Backups (PLAN P3-D8 to P3-D12, Phase 3 step 3). Each hosting account has a
// restic repository on the server, encrypted with a random password sealed
// by the keyring. A backup dumps the account's databases into the home's
// staging folder, snapshots the home, then applies the retention policy.
const (
	TypeBackupRun      = "backup:run"
	TypeBackupRestore  = "backup:restore"
	TypeBackupSchedule = "backup:schedule"
	// BackupScheduleEvery is how often the worker looks for due backups.
	BackupScheduleEvery = 5 * time.Minute
	backupJobTimeout    = 6*time.Hour + 10*time.Minute
	// BackupStaging is where database dumps go before the snapshot (the
	// agent removes it afterwards).
	BackupStaging = ".orbio-backup"
)

// Backup triggers.
const (
	BackupManual   = "manual"
	BackupSchedule = "schedule"
)

type backupPayload struct {
	Trigger    string    `json:"trigger,omitempty"`
	SnapshotID uuid.UUID `json:"snapshot_id,omitzero"` // backup_snapshots.id, for a restore
	Path       string    `json:"path,omitempty"`
	Overwrite  bool      `json:"overwrite,omitempty"`
	Database   string    `json:"database,omitempty"`  // restore this database (short name) from its dump
	MailboxID  uuid.UUID `json:"mailbox_id,omitzero"` // restore this mailbox's mail
}

// BackupAAD binds an account's sealed repository password to the account.
func BackupAAD(accountID uuid.UUID) string { return "account_backup:" + accountID.String() }

// EnsureBackupSettings returns the account's backup row, making it (with a
// new repository password and a run time between 01:00 and 05:00 UTC) on
// first use. Safe to race: the first insert wins.
func EnsureBackupSettings(ctx context.Context, q *sqlc.Queries, keys *crypto.Keyring, accountID uuid.UUID) (sqlc.AccountBackup, error) {
	b, err := q.GetAccountBackups(ctx, accountID)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return b, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return b, err
	}
	sealed, err := keys.Seal([]byte(base64.RawURLEncoding.EncodeToString(raw)), BackupAAD(accountID))
	if err != nil {
		return b, err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(240))
	if err != nil {
		return b, err
	}
	return q.CreateAccountBackups(ctx, sqlc.CreateAccountBackupsParams{AccountID: accountID, PasswordSealed: sealed, RunMinute: int32(60 + n.Int64())}) // #nosec G115 -- < 300
}

// EnqueueBackupRun queues a backup of an account.
func (c *Client) EnqueueBackupRun(ctx context.Context, owner, accountID uuid.UUID, trigger string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeBackupRun, jobPayload{AccountID: accountID, Backup: &backupPayload{Trigger: trigger}}, backupJobTimeout)
}

// EnqueueDatabaseRestore queues loading a database's dump from a snapshot.
func (c *Client) EnqueueDatabaseRestore(ctx context.Context, owner, accountID, snapshotID uuid.UUID, database string) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeBackupRestore, jobPayload{AccountID: accountID, Backup: &backupPayload{SnapshotID: snapshotID, Database: database}}, backupJobTimeout)
}

// EnqueueMailboxRestore queues bringing a mailbox's mail back from a snapshot.
func (c *Client) EnqueueMailboxRestore(ctx context.Context, owner, accountID, snapshotID, mailboxID uuid.UUID) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeBackupRestore, jobPayload{AccountID: accountID, Backup: &backupPayload{SnapshotID: snapshotID, MailboxID: mailboxID}}, backupJobTimeout)
}

// EnqueueBackupRestore queues restoring path from a snapshot.
func (c *Client) EnqueueBackupRestore(ctx context.Context, owner, accountID, snapshotID uuid.UUID, path string, overwrite bool) (sqlc.Job, error) {
	return c.enqueue(ctx, owner, TypeBackupRestore, jobPayload{AccountID: accountID, Backup: &backupPayload{SnapshotID: snapshotID, Path: path, Overwrite: overwrite}}, backupJobTimeout)
}

func (w *Worker) backupJob(ctx context.Context, t *asynq.Task) error {
	ctx, job, p, rec, err := w.begin(ctx, t)
	if err != nil {
		return err
	}
	if p.Backup == nil {
		p.Backup = &backupPayload{}
	}
	restore := t.Type() == TypeBackupRestore
	var a sqlc.HostingAccount
	var detail string
	a, err = w.backupAccount(ctx, p.AccountID)
	if err == nil {
		if restore {
			detail, err = w.runRestore(ctx, rec, a, p.Backup)
		} else {
			detail, err = w.runBackup(ctx, rec, a, p.Backup.Trigger)
		}
	}
	rec.Finish(ctx, err)
	bg := context.WithoutCancel(ctx)
	if !restore {
		st, msg := "succeeded", (*string)(nil)
		if err != nil {
			e := err.Error()
			st, msg = "failed", &e
			if len(e) > 500 {
				e = e[:500]
			}
		}
		_ = w.Q.FinishBackup(bg, sqlc.FinishBackupParams{AccountID: p.AccountID, Status: &st, Error: msg})
	}

	name := a.Name
	if name == "" {
		name = "an account"
	}
	title, action, result := "Backup of "+name+" finished", "backup.run.finish", audit.Success
	if restore {
		title, action = "Restore in "+name+" finished", "backup.restore.finish"
	}
	if err != nil {
		result = audit.Error
		if restore {
			title = "Restore in " + name + " failed"
		} else {
			title = "Backup of " + name + " failed"
		}
	}
	// A scheduled backup that worked is not worth a notification.
	if restore || err != nil || p.Backup.Trigger == BackupManual {
		link := "/backups?account=" + p.AccountID.String()
		_ = w.Q.CreateNotification(bg, sqlc.CreateNotificationParams{UserID: job.OwnerID, Kind: "job", Title: title, Body: detail, Link: &link})
	}
	meta := map[string]any{"account": a.Name, "job_id": job.ID.String(), "trigger": p.Backup.Trigger}
	if restore {
		meta = map[string]any{"account": a.Name, "job_id": job.ID.String(), "path": p.Backup.Path, "overwrite": p.Backup.Overwrite}
		if p.Backup.Database != "" {
			meta = map[string]any{"account": a.Name, "job_id": job.ID.String(), "database": p.Backup.Database}
		}
		if p.Backup.MailboxID != uuid.Nil {
			meta = map[string]any{"account": a.Name, "job_id": job.ID.String(), "mailbox_id": p.Backup.MailboxID.String()}
		}
	}
	if err != nil {
		meta["error"] = err.Error()
	}
	_ = w.Audit.Write(bg, audit.Entry{Action: action, TargetType: "hosting_account", TargetID: p.AccountID.String(), Result: result, Metadata: meta})
	return nil
}

func (w *Worker) backupAccount(ctx context.Context, id uuid.UUID) (sqlc.HostingAccount, error) {
	a, err := w.Q.GetHostingAccount(ctx, id)
	if err != nil {
		return a, errors.New("the hosting account no longer exists")
	}
	if a.Status != AccountActive {
		return a, fmt.Errorf("the hosting account is %s", a.Status)
	}
	return a, nil
}

func (w *Worker) backupPassword(ctx context.Context, accountID uuid.UUID) (sqlc.AccountBackup, string, error) {
	b, err := EnsureBackupSettings(ctx, w.Q, w.Keys, accountID)
	if err != nil {
		return b, "", err
	}
	pw, err := w.Keys.Open(b.PasswordSealed, BackupAAD(accountID))
	if err != nil {
		return b, "", errors.New("the backup password cannot be opened (was the master key changed?)")
	}
	return b, string(pw), nil
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (w *Worker) runBackup(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, trigger string) (string, error) {
	b, repo, dest, err := w.backupRepo(ctx, a.ID)
	if err != nil {
		return "", err
	}
	ag := agentAccount(a)
	// A failed run may have left dumps behind; export refuses to overwrite.
	if err := w.Agent.CleanBackupStaging(ctx, ag); err != nil {
		return "", agentFailure(err)
	}
	dbs, err := w.Q.ListCustomerDatabases(ctx, a.ID)
	if err != nil {
		return "", err
	}
	names := []string{}
	for i, d := range dbs {
		short := shortName(a, d.Name)
		rec.Log(ctx, "info", "Dumping database %s", d.Name)
		if _, err := w.Agent.ExportDatabase(ctx, ag, short, BackupStaging+"/databases/"+short+".sql.gz"); err != nil {
			_ = w.Agent.CleanBackupStaging(context.WithoutCancel(ctx), ag)
			return "", agentFailure(err)
		}
		names = append(names, short)
		rec.Progress(ctx, int32(5+25*(i+1)/len(dbs))) // #nosec G115 -- 5..30
	}
	rec.Progress(ctx, 30)
	man, err := BuildBackupManifest(ctx, w.Q, a, time.Now())
	if err != nil {
		return "", err
	}
	if repo.S3 != nil {
		rec.Log(ctx, "info", "Making a snapshot of the home folder and mail in %s", dest)
	} else {
		rec.Log(ctx, "info", "Making a snapshot of the home folder and mail")
	}
	res, err := w.Agent.BackupAccount(ctx, ag, repo, man)
	if err != nil {
		return "", agentFailure(err)
	}
	snap, err := w.Q.CreateBackupSnapshot(ctx, sqlc.CreateBackupSnapshotParams{
		AccountID: a.ID, SnapshotID: res.GetSnapshotId(),
		Files: int64(min(res.GetFiles(), 1<<62)), TotalBytes: int64(min(res.GetTotalBytes(), 1<<62)), AddedBytes: int64(min(res.GetAddedBytes(), 1<<62)), // #nosec G115 -- capped
		Databases: names, Trigger: trigger, Destination: dest,
	})
	if err != nil {
		return "", err
	}
	done := fmt.Sprintf("Snapshot %s: %d files, %s, %s new", snap.SnapshotID[:8], res.GetFiles(), humanBytes(res.GetTotalBytes()), humanBytes(res.GetAddedBytes()))
	rec.Log(ctx, "info", "✓ %s", done)
	if len(names) > 0 {
		rec.Log(ctx, "info", "✓ %d database dump(s) in %s/databases", len(names), BackupStaging)
	}
	rec.Progress(ctx, 85)
	rec.Log(ctx, "info", "Keeping %d daily, %d weekly and %d monthly snapshots", b.KeepDaily, b.KeepWeekly, b.KeepMonthly)
	kept, err := w.Agent.ForgetBackups(ctx, ag, repo, uint32(b.KeepDaily), uint32(b.KeepWeekly), uint32(b.KeepMonthly)) // #nosec G115 -- CHECK constraints keep these small and positive
	if err != nil {
		// The snapshot is safe; old ones stay until the next run.
		rec.Log(ctx, "warn", "Old snapshots were not pruned: %s", agentclient.ErrorCode(err))
		return done, nil
	}
	if ids := kept.GetKeptSnapshotIds(); len(ids) > 0 {
		if n, err := w.Q.DeleteForgottenSnapshots(ctx, sqlc.DeleteForgottenSnapshotsParams{AccountID: a.ID, Destination: dest, Kept: ids}); err == nil && n > 0 {
			rec.Log(ctx, "info", "✓ Removed %d old snapshot(s)", n)
		}
	}
	return done, nil
}

func (w *Worker) runRestore(ctx context.Context, rec *Recorder, a sqlc.HostingAccount, p *backupPayload) (string, error) {
	snap, err := w.Q.GetBackupSnapshot(ctx, p.SnapshotID)
	if err != nil || snap.AccountID != a.ID {
		return "", errors.New("the snapshot no longer exists")
	}
	_, repo, dest, err := w.backupRepo(ctx, a.ID)
	if err != nil {
		return "", err
	}
	if snap.Destination != dest {
		return "", errors.New("the snapshot is at another backup destination than the current one")
	}
	if p.Database != "" {
		return w.runDatabaseRestore(ctx, rec, a, snap, repo, p.Database)
	}
	if p.MailboxID != uuid.Nil {
		return w.runMailboxRestore(ctx, rec, a, snap, repo, p.MailboxID)
	}
	what := p.Path
	if what == "." {
		what = "everything"
	}
	if p.Overwrite {
		rec.Log(ctx, "info", "Restoring %s from snapshot %s over the current files", what, snap.SnapshotID[:8])
	} else {
		rec.Log(ctx, "info", "Restoring %s from snapshot %s into a new folder", what, snap.SnapshotID[:8])
	}
	rec.Progress(ctx, 10)
	res, err := w.Agent.RestoreBackup(ctx, agentAccount(a), repo, snap.SnapshotID, p.Path, p.Overwrite, false)
	if err != nil {
		return "", agentFailure(err)
	}
	done := fmt.Sprintf("Restored %d files and folders into %s", res.GetFiles(), res.GetRestoredTo())
	if p.Overwrite {
		done = fmt.Sprintf("Restored %d files and folders in place", res.GetFiles())
	}
	rec.Log(ctx, "info", "✓ %s", done)
	return done, nil
}

// backupSchedule makes backup rows for new accounts and queues the
// backups that are due.
func (w *Worker) backupSchedule(ctx context.Context, _ *asynq.Task) error {
	if w.Jobs == nil || w.Keys == nil || w.Agent == nil {
		return nil
	}
	si, err := w.Agent.SystemInfo(ctx)
	if err != nil || !si.GetBackups() {
		return nil //nolint:nilerr // backups off or agent down: try again next time
	}
	ids, err := w.Q.ActiveAccountsWithoutBackups(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := EnsureBackupSettings(ctx, w.Q, w.Keys, id); err != nil {
			w.Log.Warn("backup.settings", "account", id, "err", err)
		}
	}
	due, err := w.Q.DueBackups(ctx)
	if err != nil {
		return err
	}
	for _, d := range due {
		if _, err := w.Q.MarkBackupStarted(ctx, d.AccountID); err != nil {
			continue // claimed by another worker
		}
		if _, err := w.Jobs.EnqueueBackupRun(ctx, d.OwnerID, d.AccountID, BackupSchedule); err != nil {
			w.Log.Warn("backup.enqueue", "account", d.AccountID, "err", err)
		}
	}
	return nil
}
