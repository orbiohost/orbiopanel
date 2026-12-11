package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Backups (PLAN P3-D8 to P3-D12, Phase 3 step 3): a restic repository per
// hosting account, a daily run at the account's chosen time, retention,
// browsing a snapshot and restoring a file, a folder or everything.

// backupRunningFor is how long a started backup counts as running when it
// never finished (the worker died).
const backupRunningFor = 7 * time.Hour

type backupSettingsBody struct {
	Available    bool       `json:"available" doc:"False when the server has no backup tool; the rest is still shown"`
	Enabled      bool       `json:"enabled" doc:"Back up every day at run_time"`
	RunTime      string     `json:"run_time" example:"03:30" doc:"HH:MM, UTC"`
	KeepDaily    int32      `json:"keep_daily"`
	KeepWeekly   int32      `json:"keep_weekly"`
	KeepMonthly  int32      `json:"keep_monthly"`
	Running      bool       `json:"running" doc:"A backup has started and not finished"`
	LastStarted  *time.Time `json:"last_started_at,omitempty"`
	LastFinished *time.Time `json:"last_finished_at,omitempty"`
	LastStatus   string     `json:"last_status,omitempty" enum:"succeeded,failed"`
	LastError    string     `json:"last_error,omitempty"`
	Destination  string     `json:"destination" example:"local" doc:"Where backups go now: local, or s3:<endpoint>/<bucket>[/<prefix>]"`
	Elsewhere    int64      `json:"elsewhere" doc:"Snapshots kept at an earlier destination; listed again if it is chosen again"`
}

type backupSnapshotBody struct {
	ID         uuid.UUID `json:"id"`
	SnapshotID string    `json:"snapshot_id" doc:"restic's snapshot id"`
	Files      int64     `json:"files"`
	TotalBytes int64     `json:"total_bytes"`
	AddedBytes int64     `json:"added_bytes" doc:"New data this snapshot stored"`
	Databases  []string  `json:"databases" doc:"Databases dumped into .orbio-backup/databases"`
	Trigger    string    `json:"trigger" enum:"manual,schedule"`
	CreatedAt  time.Time `json:"created_at"`
}

func toBackupSnapshot(s sqlc.BackupSnapshot) backupSnapshotBody {
	dbs := s.Databases
	if dbs == nil {
		dbs = []string{}
	}
	return backupSnapshotBody{ID: s.ID, SnapshotID: s.SnapshotID, Files: s.Files, TotalBytes: s.TotalBytes, AddedBytes: s.AddedBytes, Databases: dbs, Trigger: s.Trigger, CreatedAt: s.CreatedAt}
}

func backupRunning(b sqlc.AccountBackup, now time.Time) bool {
	if b.LastStartedAt == nil || now.Sub(*b.LastStartedAt) > backupRunningFor {
		return false
	}
	return b.LastFinishedAt == nil || b.LastFinishedAt.Before(*b.LastStartedAt)
}

func toBackupSettings(b sqlc.AccountBackup, available bool, now time.Time) backupSettingsBody {
	o := backupSettingsBody{
		Available: available, Enabled: b.Enabled, RunTime: fmt.Sprintf("%02d:%02d", b.RunMinute/60, b.RunMinute%60),
		KeepDaily: b.KeepDaily, KeepWeekly: b.KeepWeekly, KeepMonthly: b.KeepMonthly,
		Running: backupRunning(b, now), LastStarted: b.LastStartedAt, LastFinished: b.LastFinishedAt,
	}
	if b.LastStatus != nil {
		o.LastStatus = *b.LastStatus
	}
	if b.LastError != nil {
		o.LastError = *b.LastError
	}
	return o
}

// parseRunTime turns "HH:MM" into minutes after midnight.
func parseRunTime(s string) (int32, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, false
	}
	return int32(t.Hour()*60 + t.Minute()), true // #nosec G115 -- < 1440
}

// backupAccount loads the account for a backup call.
func (s *Server) backupAccount(ctx context.Context, id uuid.UUID, write bool) (sqlc.HostingAccount, *reqctx.Principal, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, nil, err
	}
	action := authz.BackupRead
	if write {
		action = authz.BackupWrite
	}
	a, _, err := s.loadAccountFor(ctx, id, action)
	if err != nil {
		return a, p, err
	}
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return a, p, apiErr(http.StatusConflict, "account_deleting")
	}
	if write {
		if a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended {
			return a, p, apiErr(http.StatusConflict, "account_suspended")
		}
		if err := s.limit(ctx, ratelimit.BackupPerUser, p.UserID.String()); err != nil {
			return a, p, err
		}
	}
	return a, p, nil
}

func (s *Server) backupsAvailable(ctx context.Context) bool {
	if s.Agent == nil {
		return false
	}
	si, err := s.Agent.SystemInfo(ctx)
	return err == nil && si.GetBackups()
}

// loadSnapshotFor fetches a snapshot and its account (404 when the caller
// may not read the account).
func (s *Server) loadSnapshotFor(ctx context.Context, id uuid.UUID, write bool) (sqlc.BackupSnapshot, sqlc.HostingAccount, *reqctx.Principal, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.BackupSnapshot{}, sqlc.HostingAccount{}, nil, err
	}
	snap, err := s.Q.GetBackupSnapshot(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return snap, sqlc.HostingAccount{}, nil, errNotFound()
	} else if err != nil {
		return snap, sqlc.HostingAccount{}, nil, errInternal()
	}
	a, p, err := s.backupAccount(ctx, snap.AccountID, write)
	return snap, a, p, err
}

// backupPath checks a path inside a snapshot: relative to the home, clean,
// "." for the home itself.
func backupPath(p string) (string, error) {
	p = strings.Trim(p, "/")
	if p == "" {
		return ".", nil
	}
	if len(p) > maxFilePath || strings.ContainsRune(p, 0) || !utf8.ValidString(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return "", apiErr(http.StatusUnprocessableEntity, "invalid_path")
	}
	return p, nil
}

var backupErrorStatus = map[string]int{
	"backups_unavailable": http.StatusServiceUnavailable, "backup_busy": http.StatusConflict,
	"snapshot_missing": http.StatusNotFound, "invalid_backup_request": http.StatusUnprocessableEntity,
	"invalid_backup_destination": http.StatusUnprocessableEntity, "backup_destination_failed": http.StatusBadGateway,
	"path_not_found": http.StatusNotFound, "not_a_directory": http.StatusUnprocessableEntity,
}

func (s *Server) backupErr(err error) error {
	code := agentclient.ErrorCode(err)
	if st, ok := backupErrorStatus[code]; ok {
		return apiErr(st, code)
	}
	if code != "agent_unavailable" {
		s.Log.Warn("agent.backups", "err", err)
		code = "agent_error"
	}
	return apiErr(http.StatusBadGateway, code)
}

func (s *Server) registerBackups() {
	tags := []string{"backups"}
	accepted := func(id, method, path, summary string) huma.Operation {
		o := op(id, method, path, summary, tags, false)
		o.DefaultStatus = http.StatusAccepted
		return o
	}
	type accountIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type settingsOut struct {
		Body struct {
			Settings  backupSettingsBody   `json:"settings"`
			Snapshots []backupSnapshotBody `json:"snapshots" doc:"Newest first"`
		}
	}
	load := func(ctx context.Context, a sqlc.HostingAccount) (*settingsOut, error) {
		if s.Keys == nil {
			return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
		}
		b, err := jobs.EnsureBackupSettings(ctx, s.Q, s.Keys, a.ID)
		if err != nil {
			return nil, errInternal()
		}
		_, dest, err := jobs.OpenBackupDestination(ctx, s.Q, s.Keys)
		if err != nil {
			s.Log.Warn("backup.destination", "err", err)
			return nil, errInternal()
		}
		snaps, err := s.Q.ListBackupSnapshots(ctx, sqlc.ListBackupSnapshotsParams{AccountID: a.ID, Destination: dest})
		if err != nil {
			return nil, errInternal()
		}
		elsewhere, err := s.Q.CountOtherDestinationSnapshots(ctx, sqlc.CountOtherDestinationSnapshotsParams{AccountID: a.ID, Destination: dest})
		if err != nil {
			return nil, errInternal()
		}
		o := &settingsOut{}
		o.Body.Settings = toBackupSettings(b, s.backupsAvailable(ctx), s.now())
		o.Body.Settings.Destination, o.Body.Settings.Elsewhere = dest, elsewhere
		o.Body.Snapshots = make([]backupSnapshotBody, 0, len(snaps))
		for _, sn := range snaps {
			o.Body.Snapshots = append(o.Body.Snapshots, toBackupSnapshot(sn))
		}
		return o, nil
	}

	huma.Register(s.api, op("getBackups", http.MethodGet, "/api/v1/accounts/{id}/backups", "An account's backup settings and snapshots", tags, false),
		func(ctx context.Context, in *accountIn) (*settingsOut, error) {
			a, _, err := s.backupAccount(ctx, in.AccountID, false)
			if err != nil {
				return nil, err
			}
			return load(ctx, a)
		})

	type updateIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Enabled     bool   `json:"enabled"`
			RunTime     string `json:"run_time" pattern:"^[0-2][0-9]:[0-5][0-9]$" example:"03:30" doc:"HH:MM, UTC"`
			KeepDaily   int32  `json:"keep_daily" minimum:"1" maximum:"60"`
			KeepWeekly  int32  `json:"keep_weekly" minimum:"0" maximum:"52"`
			KeepMonthly int32  `json:"keep_monthly" minimum:"0" maximum:"36"`
		}
	}
	huma.Register(s.api, op("updateBackups", http.MethodPut, "/api/v1/accounts/{id}/backups", "Change an account's backup schedule and retention", tags, false),
		func(ctx context.Context, in *updateIn) (*settingsOut, error) {
			minute, ok := parseRunTime(in.Body.RunTime)
			if !ok {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_run_time")
			}
			a, _, err := s.backupAccount(ctx, in.AccountID, true)
			if err != nil {
				return nil, err
			}
			if s.Keys == nil {
				return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
			}
			old, err := jobs.EnsureBackupSettings(ctx, s.Q, s.Keys, a.ID)
			if err != nil {
				return nil, errInternal()
			}
			if _, err := s.Q.UpdateAccountBackups(ctx, sqlc.UpdateAccountBackupsParams{
				AccountID: a.ID, Enabled: in.Body.Enabled, RunMinute: minute,
				KeepDaily: in.Body.KeepDaily, KeepWeekly: in.Body.KeepWeekly, KeepMonthly: in.Body.KeepMonthly,
			}); err != nil {
				return nil, errInternal()
			}
			s.auditDB(ctx, a, "backup.settings", "hosting_account", a.ID, nil, map[string]any{
				"account": a.Name, "enabled": in.Body.Enabled, "was_enabled": old.Enabled, "run_time": in.Body.RunTime,
				"keep": fmt.Sprintf("%d/%d/%d", in.Body.KeepDaily, in.Body.KeepWeekly, in.Body.KeepMonthly),
			})
			return load(ctx, a)
		})

	type jobOut struct {
		Body struct {
			Job jobBody `json:"job"`
		}
	}
	huma.Register(s.api, accepted("runBackup", http.MethodPost, "/api/v1/accounts/{id}/backups/run", "Back up an account now"),
		func(ctx context.Context, in *accountIn) (*jobOut, error) {
			a, p, err := s.backupAccount(ctx, in.AccountID, true)
			if err != nil {
				return nil, err
			}
			if s.Keys == nil || !s.backupsAvailable(ctx) {
				return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
			}
			b, err := jobs.EnsureBackupSettings(ctx, s.Q, s.Keys, a.ID)
			if err != nil {
				return nil, errInternal()
			}
			if backupRunning(b, s.now()) {
				return nil, apiErr(http.StatusConflict, "backup_running")
			}
			if _, err := s.Q.MarkBackupStarted(ctx, a.ID); errors.Is(err, pgx.ErrNoRows) {
				return nil, apiErr(http.StatusConflict, "backup_running")
			} else if err != nil {
				return nil, errInternal()
			}
			job, err := s.Jobs.EnqueueBackupRun(ctx, p.UserID, a.ID, jobs.BackupManual)
			if err != nil {
				return nil, errInternal()
			}
			s.auditDB(ctx, a, "backup.run", "hosting_account", a.ID, nil, map[string]any{"account": a.Name, "job_id": job.ID.String()})
			o := &jobOut{}
			o.Body.Job = toJobBody(job)
			return o, nil
		})

	type filesIn struct {
		ID   uuid.UUID `path:"id"`
		Path string    `query:"path" maxLength:"4096" doc:"A folder relative to the home; empty for the home"`
	}
	type filesOut struct {
		Body struct {
			Path      string          `json:"path"`
			Entries   []fileEntryBody `json:"entries"`
			Truncated bool            `json:"truncated"`
		}
	}
	huma.Register(s.api, op("listBackupFiles", http.MethodGet, "/api/v1/backups/{id}/files", "List a folder inside a snapshot", tags, false),
		func(ctx context.Context, in *filesIn) (*filesOut, error) {
			rel, err := backupPath(in.Path)
			if err != nil {
				return nil, err
			}
			snap, a, p, err := s.loadSnapshotFor(ctx, in.ID, false)
			if err != nil {
				return nil, err
			}
			// Each listing starts a container; bound it like a write.
			if err := s.limit(ctx, ratelimit.BackupPerUser, p.UserID.String()); err != nil {
				return nil, err
			}
			repo, err := s.snapshotRepo(ctx, a, snap)
			if err != nil {
				return nil, err
			}
			res, err := s.Agent.ListBackupFiles(ctx, agentAccount(a), repo, snap.SnapshotID, rel)
			if err != nil {
				return nil, s.backupErr(err)
			}
			o := &filesOut{}
			o.Body.Path, o.Body.Truncated = rel, res.GetTruncated()
			if rel == "." {
				o.Body.Path = ""
			}
			o.Body.Entries = make([]fileEntryBody, 0, len(res.GetEntries()))
			for _, e := range res.GetEntries() {
				o.Body.Entries = append(o.Body.Entries, toFileEntry(e))
			}
			return o, nil
		})

	type restoreIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Path      string `json:"path,omitempty" maxLength:"4096" doc:"A file or folder relative to the home; empty restores everything"`
			Overwrite bool   `json:"overwrite,omitempty" doc:"Put the files back in place, replacing the current ones (needs a recent sign-in). Otherwise they go to a new restored-<snapshot> folder."`
		}
	}
	huma.Register(s.api, accepted("restoreBackup", http.MethodPost, "/api/v1/backups/{id}/restore", "Restore a file, a folder or everything from a snapshot"),
		func(ctx context.Context, in *restoreIn) (*jobOut, error) {
			rel, err := backupPath(in.Body.Path)
			if err != nil {
				return nil, err
			}
			snap, a, p, err := s.loadSnapshotFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if in.Body.Overwrite {
				if err := s.requireReauth(p); err != nil {
					return nil, err
				}
			}
			if !s.backupsAvailable(ctx) {
				return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
			}
			if _, err := s.snapshotRepo(ctx, a, snap); err != nil {
				return nil, err
			}
			job, err := s.Jobs.EnqueueBackupRestore(ctx, p.UserID, a.ID, snap.ID, rel, in.Body.Overwrite)
			if err != nil {
				return nil, errInternal()
			}
			s.auditDB(ctx, a, "backup.restore", "hosting_account", a.ID, nil, map[string]any{
				"account": a.Name, "snapshot": snap.SnapshotID, "path": rel, "overwrite": in.Body.Overwrite, "job_id": job.ID.String(),
			})
			o := &jobOut{}
			o.Body.Job = toJobBody(job)
			return o, nil
		})

	type restoreDBIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Database string `json:"database" minLength:"1" maxLength:"64" doc:"One of the snapshot's databases (without the account prefix)"`
		}
	}
	huma.Register(s.api, accepted("restoreBackupDatabase", http.MethodPost, "/api/v1/backups/{id}/restore-database", "Load a database's dump from a snapshot over the database (needs a recent sign-in)"),
		func(ctx context.Context, in *restoreDBIn) (*jobOut, error) {
			snap, a, p, err := s.loadSnapshotFor(ctx, in.ID, true)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(snap.Databases, in.Body.Database) {
				return nil, apiErr(http.StatusUnprocessableEntity, "snapshot_has_no_database")
			}
			if err := s.requireReauth(p); err != nil {
				return nil, err
			}
			dbs, err := s.Q.ListCustomerDatabases(ctx, a.ID)
			if err != nil {
				return nil, errInternal()
			}
			if !slices.ContainsFunc(dbs, func(d sqlc.CustomerDatabase) bool { return d.Name == a.Name+"_"+in.Body.Database }) {
				return nil, apiErr(http.StatusConflict, "database_missing")
			}
			if !s.backupsAvailable(ctx) {
				return nil, apiErr(http.StatusServiceUnavailable, "backups_unavailable")
			}
			if _, err := s.snapshotRepo(ctx, a, snap); err != nil {
				return nil, err
			}
			job, err := s.Jobs.EnqueueDatabaseRestore(ctx, p.UserID, a.ID, snap.ID, in.Body.Database)
			if err != nil {
				return nil, errInternal()
			}
			s.auditDB(ctx, a, "backup.restore_database", "hosting_account", a.ID, nil, map[string]any{
				"account": a.Name, "snapshot": snap.SnapshotID, "database": in.Body.Database, "job_id": job.ID.String(),
			})
			o := &jobOut{}
			o.Body.Job = toJobBody(job)
			return o, nil
		})

	s.registerBackupDestination(tags)
}

// snapshotRepo is the repository a snapshot is in; refused (409
// snapshot_elsewhere) when the snapshot is at another destination than the
// current one.
func (s *Server) snapshotRepo(ctx context.Context, a sqlc.HostingAccount, snap sqlc.BackupSnapshot) (agentclient.BackupRepo, error) {
	s3, dest, err := jobs.OpenBackupDestination(ctx, s.Q, s.Keys)
	if err != nil {
		s.Log.Warn("backup.destination", "err", err)
		return agentclient.BackupRepo{}, errInternal()
	}
	if snap.Destination != dest {
		return agentclient.BackupRepo{}, apiErr(http.StatusConflict, "snapshot_elsewhere")
	}
	b, err := s.Q.GetAccountBackups(ctx, a.ID)
	if err != nil {
		return agentclient.BackupRepo{}, errInternal()
	}
	pw, err := s.Keys.Open(b.PasswordSealed, jobs.BackupAAD(a.ID))
	if err != nil {
		return agentclient.BackupRepo{}, errInternal()
	}
	return agentclient.BackupRepo{Password: string(pw), S3: s3}, nil
}
