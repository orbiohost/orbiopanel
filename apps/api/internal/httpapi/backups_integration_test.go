//go:build integration

package httpapi

import (
	"context"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// fakeBackups answers SystemInfo with backups on and lists one folder.
type fakeBackups struct {
	agentv1.UnimplementedAgentServiceServer
	mu       sync.Mutex
	password string
	s3       *agentv1.BackupS3
	listed   []string
}

func (f *fakeBackups) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	return &agentv1.SystemInfoResponse{Backups: true}, nil
}

func (f *fakeBackups) ListBackupFiles(_ context.Context, r *agentv1.ListBackupFilesRequest) (*agentv1.ListBackupFilesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.password = r.GetPassword()
	f.s3 = r.GetS3()
	f.listed = append(f.listed, r.GetSnapshotId()+":"+r.GetPath())
	if r.GetPath() == "missing" {
		return nil, status.Error(codes.NotFound, "path_not_found")
	}
	return &agentv1.ListBackupFilesResponse{Entries: []*agentv1.FileEntry{
		{Name: "public_html", Kind: agentv1.FileKind_FILE_KIND_DIR, Mode: 0o755},
		{Name: "notes.txt", Kind: agentv1.FileKind_FILE_KIND_FILE, Size: 12, Mode: 0o644},
	}}, nil
}

func TestBackups(t *testing.T) {
	agent := &fakeBackups{}
	e := newEnvWith(t, agent)
	// The destination is one row for the whole server: start and end local.
	local := func() {
		if _, err := e.q.UpdateBackupDestination(context.Background(), sqlc.UpdateBackupDestinationParams{Kind: "local"}); err != nil {
			t.Fatal(err)
		}
	}
	local()
	t.Cleanup(local)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/backups"

	got := b.must(200, "GET", base, nil)
	st := got["settings"].(map[string]any)
	if st["available"] != true || st["enabled"] != true || st["keep_daily"] != float64(7) || len(got["snapshots"].([]any)) != 0 {
		t.Fatalf("settings %v", got)
	}
	rt := st["run_time"].(string)
	if rt < "01:00" || rt >= "05:00" {
		t.Errorf("run time %s outside 01:00-05:00", rt)
	}
	// The repository password is sealed, random and stable.
	row, err := e.q.GetAccountBackups(context.Background(), acc.ID)
	if err != nil || len(row.PasswordSealed) < 40 {
		t.Fatalf("row %v %v", row, err)
	}

	upd := b.must(200, "PUT", base, map[string]any{"enabled": false, "run_time": "23:45", "keep_daily": 3, "keep_weekly": 0, "keep_monthly": 12})
	if s := upd["settings"].(map[string]any); s["enabled"] != false || s["run_time"] != "23:45" || s["keep_monthly"] != float64(12) {
		t.Fatalf("updated %v", upd)
	}
	for _, bad := range []map[string]any{
		{"enabled": true, "run_time": "24:00", "keep_daily": 3, "keep_weekly": 0, "keep_monthly": 0},
		{"enabled": true, "run_time": "02:00", "keep_daily": 0, "keep_weekly": 0, "keep_monthly": 0},
	} {
		b.must(422, "PUT", base, bad)
	}

	// Back up now: a job; a second press while it runs is refused.
	job := b.must(202, "POST", base+"/run", nil)["job"].(map[string]any)
	if job["kind"] != "backup:run" || job["status"] != "queued" {
		t.Fatalf("job %v", job)
	}
	if _, r := b.do("POST", base+"/run", nil); r["detail"] != "backup_running" {
		t.Fatalf("second run %v", r)
	}

	snap, err := e.q.CreateBackupSnapshot(context.Background(), sqlc.CreateBackupSnapshotParams{
		AccountID: acc.ID, SnapshotID: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Files: 2, TotalBytes: 100, AddedBytes: 100, Databases: []string{"wp"}, Trigger: "manual", Destination: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if snaps := b.must(200, "GET", base, nil)["snapshots"].([]any); len(snaps) != 1 || snaps[0].(map[string]any)["databases"].([]any)[0] != "wp" {
		t.Fatalf("snapshots %v", snaps)
	}
	files := "/api/v1/backups/" + snap.ID.String() + "/files"
	ls := b.must(200, "GET", files+"?path=/", nil)
	if ls["path"] != "" || len(ls["entries"].([]any)) != 2 {
		t.Fatalf("ls %v", ls)
	}
	b.must(200, "GET", files+"?path=public_html/", nil)
	b.must(404, "GET", files+"?path=missing", nil)
	for _, bad := range []string{"..", "../etc", "a/../../b", "a//b"} {
		b.must(422, "GET", files+"?path="+bad, nil)
	}
	agent.mu.Lock()
	if len(agent.password) != 43 || agent.listed[0] != snap.SnapshotID+":." || agent.listed[1] != snap.SnapshotID+":public_html" {
		t.Errorf("agent saw %q %v", agent.password, agent.listed)
	}
	agent.mu.Unlock()

	restore := "/api/v1/backups/" + snap.ID.String() + "/restore"
	if j := b.must(202, "POST", restore, map[string]any{"path": "public_html"})["job"].(map[string]any); j["kind"] != "backup:restore" {
		t.Fatalf("restore %v", j)
	}
	// Overwriting the live files needs a recent sign-in.
	e.expireReauth(b)
	if _, r := b.do("POST", restore, map[string]any{"overwrite": true}); r["detail"] != "reauth_required" {
		t.Fatalf("overwrite without reauth %v", r)
	}
	b.must(202, "POST", restore, map[string]any{"path": "public_html"})

	// A database restore: only a database the snapshot has, a recent
	// sign-in, and the database must still exist.
	rdb := "/api/v1/backups/" + snap.ID.String() + "/restore-database"
	if _, r := b.do("POST", rdb, map[string]any{"database": "shop"}); r["detail"] != "snapshot_has_no_database" {
		t.Fatalf("restore a database not in the snapshot: %v", r)
	}
	if _, r := b.do("POST", rdb, map[string]any{"database": "wp"}); r["detail"] != "reauth_required" {
		t.Fatalf("database restore without reauth: %v", r)
	}
	b = e.browser()
	b.login(email)
	if _, r := b.do("POST", rdb, map[string]any{"database": "wp"}); r["detail"] != "database_missing" {
		t.Fatalf("restore into a deleted database: %v", r)
	}
	if _, err := e.q.CreateCustomerDatabase(context.Background(), sqlc.CreateCustomerDatabaseParams{AccountID: acc.ID, Name: acc.Name + "_wp"}); err != nil {
		t.Fatal(err)
	}
	if j := b.must(202, "POST", rdb, map[string]any{"database": "wp"})["job"].(map[string]any); j["kind"] != "backup:restore" {
		t.Fatalf("database restore %v", j)
	}

	// The destination is the admin's: customers cannot read or change it.
	dest := "/api/v1/backups/destination"
	b.must(403, "GET", dest, nil)
	s3 := map[string]any{"kind": "s3", "endpoint": "S3.Example.com", "bucket": "orbio-backups", "prefix": "/server1/", "region": "eu-west-1", "access_key_id": "AKIAEXAMPLE", "secret_access_key": "s3cret/Key+value"}
	b.must(403, "PUT", dest, s3)
	_, adminEmail := e.createUser(authz.RoleAdmin)
	ab := e.browser()
	ab.login(adminEmail)
	if d := ab.must(200, "GET", dest, nil); d["kind"] != "local" || d["key"] != "local" || d["has_secret"] != false {
		t.Fatalf("default destination %v", d)
	}
	for _, mod := range []map[string]any{{"endpoint": "https://x.example.com"}, {"bucket": "A_B"}, {"prefix": "a/../b"}, {"secret_access_key": "has space"}} {
		bad := map[string]any{}
		for k, v := range s3 {
			bad[k] = v
		}
		for k, v := range mod {
			bad[k] = v
		}
		if _, r := ab.do("PUT", dest, bad); r["detail"] != "invalid_backup_destination" {
			t.Errorf("%v: %v", mod, r)
		}
	}
	d := ab.must(200, "PUT", dest, s3)
	if d["key"] != "s3:s3.example.com/orbio-backups/server1" || d["has_secret"] != true || d["secret_access_key"] != nil {
		t.Fatalf("s3 destination %v", d)
	}
	// An empty secret keeps the stored one.
	s3["secret_access_key"], s3["region"] = "", "us-east-1"
	if d := ab.must(200, "PUT", dest, s3); d["region"] != "us-east-1" || d["has_secret"] != true {
		t.Fatalf("keep secret %v", d)
	}
	row2, _ := e.q.GetBackupDestination(context.Background())
	if string(row2.S3SecretSealed) == "s3cret/Key+value" || len(row2.S3SecretSealed) < 40 {
		t.Fatal("secret not sealed")
	}
	// The local snapshot is now elsewhere: not listed, not restorable.
	got = b.must(200, "GET", base, nil)
	if st := got["settings"].(map[string]any); st["destination"] != "s3:s3.example.com/orbio-backups/server1" || st["elsewhere"] != float64(1) || len(got["snapshots"].([]any)) != 0 {
		t.Fatalf("after switching %v", got)
	}
	if _, r := b.do("GET", files, nil); r["detail"] != "snapshot_elsewhere" {
		t.Fatalf("listing a snapshot elsewhere: %v", r)
	}
	s3snap, err := e.q.CreateBackupSnapshot(context.Background(), sqlc.CreateBackupSnapshotParams{
		AccountID: acc.ID, SnapshotID: "abcdef0123456789", Databases: []string{}, Trigger: "manual", Destination: "s3:s3.example.com/orbio-backups/server1",
	})
	if err != nil {
		t.Fatal(err)
	}
	b.must(200, "GET", "/api/v1/backups/"+s3snap.ID.String()+"/files", nil)
	agent.mu.Lock()
	if agent.s3.GetBucket() != "orbio-backups" || agent.s3.GetSecretAccessKey() != "s3cret/Key+value" || agent.s3.GetPrefix() != "server1" || agent.s3.GetRegion() != "us-east-1" {
		t.Errorf("agent got %v", agent.s3)
	}
	agent.mu.Unlock()
	e.expireReauth(ab)
	if _, r := ab.do("PUT", dest, map[string]any{"kind": "local"}); r["detail"] != "reauth_required" {
		t.Fatalf("destination change without reauth: %v", r)
	}
	ab = e.browser()
	ab.login(adminEmail)
	ab.must(200, "PUT", dest, map[string]any{"kind": "local"})
	b.must(200, "GET", files, nil)
	if e.auditCount("backup.destination", "backups") < 3 || e.auditCount("backup.restore_database", acc.ID.String()) != 1 {
		t.Error("destination or database restore not audited")
	}

	// Another customer sees none of it.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", base, nil)
	ob.must(404, "POST", base+"/run", nil)
	ob.must(404, "GET", files, nil)
	ob.must(404, "POST", restore, map[string]any{})

	for _, a := range []string{"backup.settings", "backup.run", "backup.restore"} {
		if e.auditCount(a, acc.ID.String()) == 0 {
			t.Errorf("audit %s missing", a)
		}
	}
}
