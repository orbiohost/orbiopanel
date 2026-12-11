//go:build integration

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/hibiken/asynq"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// fakeBackupAgent records what the backup and restore jobs ask for.
type fakeBackupAgent struct {
	agentv1.UnimplementedAgentServiceServer
	mu       sync.Mutex
	manifest []byte
	s3       *agentv1.BackupS3
	calls    []string
}

func (f *fakeBackupAgent) log(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakeBackupAgent) BackupAccount(_ context.Context, r *agentv1.BackupAccountRequest) (*agentv1.BackupAccountResponse, error) {
	if r.GetCleanupOnly() {
		f.log("clean")
		return &agentv1.BackupAccountResponse{}, nil
	}
	f.mu.Lock()
	f.manifest, f.s3 = r.GetManifest(), r.GetS3()
	f.mu.Unlock()
	f.log("backup")
	return &agentv1.BackupAccountResponse{SnapshotId: "fedcba9876543210fedcba9876543210", Files: 3, TotalBytes: 10}, nil
}

func (f *fakeBackupAgent) ExportDatabase(_ context.Context, r *agentv1.ExportDatabaseRequest) (*agentv1.ExportDatabaseResponse, error) {
	f.log("export " + r.GetName() + " " + r.GetDest())
	return &agentv1.ExportDatabaseResponse{}, nil
}

func (f *fakeBackupAgent) ForgetBackups(context.Context, *agentv1.ForgetBackupsRequest) (*agentv1.ForgetBackupsResponse, error) {
	f.log("forget")
	return &agentv1.ForgetBackupsResponse{KeptSnapshotIds: []string{"fedcba9876543210fedcba9876543210"}}, nil
}

func (f *fakeBackupAgent) RestoreBackup(_ context.Context, r *agentv1.RestoreBackupRequest) (*agentv1.RestoreBackupResponse, error) {
	f.log("restore " + r.GetPath() + " staging=" + map[bool]string{true: "yes", false: "no"}[r.GetIntoStaging()])
	return &agentv1.RestoreBackupResponse{RestoredTo: ".orbio-backup/restore", Files: 1}, nil
}

func (f *fakeBackupAgent) ImportDatabase(_ context.Context, r *agentv1.ImportDatabaseRequest) (*agentv1.ImportDatabaseResponse, error) {
	f.log("import " + r.GetName() + " " + r.GetPath())
	return &agentv1.ImportDatabaseResponse{Ok: true, BytesRead: 2048}, nil
}

func TestBackupJobs(t *testing.T) {
	agent := &fakeBackupAgent{}
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.q.UpdateBackupDestination(ctx, sqlc.UpdateBackupDestinationParams{Kind: "local"}); err != nil {
		t.Fatal(err)
	}
	owner, _ := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	if _, err := e.q.CreateCustomerDatabase(ctx, sqlc.CreateCustomerDatabaseParams{AccountID: acc.ID, Name: acc.Name + "_wp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.CreateCronJob(ctx, sqlc.CreateCronJobParams{AccountID: acc.ID, Schedule: "*/5 * * * *", Command: "php cron.php", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	w := &jobs.Worker{
		Pool: e.pool, Q: e.q, Redis: e.rdb, Agent: startFakeAgent(t, agent), Keys: e.keys,
		Audit: audit.New(e.pool, slog.New(slog.NewTextHandler(io.Discard, nil))),
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	run := func(kind string, backup map[string]any) string {
		job, err := e.q.CreateJob(ctx, sqlc.CreateJobParams{OwnerID: owner.ID, Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]any{"job_id": job.ID, "account_id": acc.ID, "backup": backup})
		if err := w.Mux().ProcessTask(ctx, asynq.NewTask(kind, b)); err != nil {
			t.Fatal(err)
		}
		j, _ := e.q.GetJob(ctx, job.ID)
		if j.Status != "succeeded" {
			t.Fatalf("%s %s: %s", kind, j.Status, e.jobLog(job.ID.String()))
		}
		return job.ID.String()
	}

	// A backup dumps the database and sends a manifest without secrets.
	run(jobs.TypeBackupRun, map[string]any{"trigger": "manual"})
	var m struct {
		Account   struct{ Name string }
		Databases []string
		Cron      []struct{ Command string }
	}
	agent.mu.Lock()
	if err := json.Unmarshal(agent.manifest, &m); err != nil || m.Account.Name != acc.Name || len(m.Databases) != 1 || len(m.Cron) != 1 || m.Cron[0].Command != "php cron.php" {
		t.Fatalf("manifest %s (%v)", agent.manifest, err)
	}
	if agent.s3 != nil || strings.Contains(string(agent.manifest), "password") {
		t.Errorf("local backup got s3 %v / manifest %s", agent.s3, agent.manifest)
	}
	agent.calls = nil
	agent.mu.Unlock()
	snaps, err := e.q.ListBackupSnapshots(ctx, sqlc.ListBackupSnapshotsParams{AccountID: acc.ID, Destination: "local"})
	if err != nil || len(snaps) != 1 || snaps[0].Databases[0] != "wp" {
		t.Fatalf("snapshots %v %v", snaps, err)
	}

	// A database restore: the dump into staging, a safety copy, the import.
	id := run(jobs.TypeBackupRestore, map[string]any{"snapshot_id": snaps[0].ID, "database": "wp"})
	agent.mu.Lock()
	got := strings.Join(agent.calls, "\n")
	agent.mu.Unlock()
	for _, want := range []string{
		"restore .orbio-backup/databases/wp.sql.gz staging=yes",
		"export wp backups/before-restore-wp-",
		"import wp .orbio-backup/restore/.orbio-backup/databases/wp.sql.gz",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("calls lack %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(agent.calls[0], "clean") || !strings.HasPrefix(agent.calls[len(agent.calls)-1], "clean") {
		t.Errorf("staging not cleaned before and after:\n%s", got)
	}
	if l := e.jobLog(id); !strings.Contains(l, "Restored database wp") {
		t.Errorf("log %s", l)
	}
}

// A finished run, failed or not, does not hold up the next one.
func TestBackupClaim(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	if _, err := jobs.EnsureBackupSettings(ctx, e.q, e.keys, acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.MarkBackupStarted(ctx, acc.ID); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if _, err := e.q.MarkBackupStarted(ctx, acc.ID); err == nil {
		t.Fatal("claimed twice while running")
	}
	st := "failed"
	if err := e.q.FinishBackup(ctx, sqlc.FinishBackupParams{AccountID: acc.ID, Status: &st}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.MarkBackupStarted(ctx, acc.ID); err != nil {
		t.Fatalf("claim after a finished run: %v", err)
	}
}
