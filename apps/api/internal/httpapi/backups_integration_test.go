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
	listed   []string
}

func (f *fakeBackups) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	return &agentv1.SystemInfoResponse{Backups: true}, nil
}

func (f *fakeBackups) ListBackupFiles(_ context.Context, r *agentv1.ListBackupFilesRequest) (*agentv1.ListBackupFilesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.password = r.GetPassword()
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
		Files: 2, TotalBytes: 100, AddedBytes: 100, Databases: []string{"wp"}, Trigger: "manual",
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
