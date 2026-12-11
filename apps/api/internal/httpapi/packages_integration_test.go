//go:build integration

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// fakeLimits records what the worker sets on the server.
type fakeLimits struct {
	agentv1.UnimplementedAgentServiceServer
	mu     sync.Mutex
	disk   map[string]uint64
	memory map[string]uint32
}

func (f *fakeLimits) SetDiskLimit(_ context.Context, r *agentv1.SetDiskLimitRequest) (*agentv1.SetDiskLimitResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disk[r.GetAccount().GetName()] = r.GetLimitMb()
	return &agentv1.SetDiskLimitResponse{Enforced: true}, nil
}

func (f *fakeLimits) EnsureAccountRuntime(_ context.Context, r *agentv1.EnsureAccountRuntimeRequest) (*agentv1.EnsureAccountRuntimeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memory[r.GetAccount().GetName()] = r.GetLimits().GetMemoryMb()
	state := "running"
	if r.GetSuspended() {
		state = "exited"
	}
	return &agentv1.EnsureAccountRuntimeResponse{State: state, Recreated: true}, nil
}

func (f *fakeLimits) SystemInfo(context.Context, *agentv1.SystemInfoRequest) (*agentv1.SystemInfoResponse, error) {
	return &agentv1.SystemInfoResponse{DiskQuota: true}, nil
}

func (f *fakeLimits) of(name string) (uint64, uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disk[name], f.memory[name]
}

func TestPackagesSetLimits(t *testing.T) {
	agent := &fakeLimits{disk: map[string]uint64{}, memory: map[string]uint32{}}
	e := newEnvWith(t, agent)
	ctx := context.Background()
	admin, adminEmail := e.createUser(authz.RoleAdmin)
	owner, ownerEmail := e.createUser(authz.RoleUser)
	a, b := e.browser(), e.browser()
	a.login(adminEmail)
	b.login(ownerEmail)
	refused := func(br *browser, want, method, path string, body any) {
		t.Helper()
		if code, r := br.do(method, path, body); r["detail"] != want {
			t.Fatalf("%s %s = %d %v, want %s", method, path, code, r, want)
		}
	}
	name := "Pkg " + uuid.NewString()[:8]
	in := func(name string, limits map[string]any) map[string]any {
		return map[string]any{"name": name, "limits": limits}
	}
	pkg := a.must(201, "POST", "/api/v1/packages", in(name, map[string]any{"sites": 1, "mailboxes": 0, "databases": 0, "apps": 0, "disk_mb": 500}))
	id := pkg["id"].(string)
	path := "/api/v1/packages/" + id
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, "DELETE FROM packages WHERE id = $1", id) })
	refused(a, "package_name_taken", "POST", "/api/v1/packages", in("  "+name+" ", map[string]any{}))
	refused(a, "invalid_name", "POST", "/api/v1/packages", in("  ", map[string]any{}))
	a.must(422, "POST", "/api/v1/packages", in(name+"x", map[string]any{"sites": -1}))
	a.must(422, "POST", "/api/v1/packages", in(name+"x", map[string]any{"disk_mb": 1}))

	if l := a.must(200, "GET", "/api/v1/packages", nil); l["disk_enforced"] != true || len(l["items"].([]any)) == 0 {
		t.Fatalf("list %v", l)
	}

	// Only administrators sell packages.
	b.must(403, "GET", "/api/v1/packages", nil)
	b.must(403, "POST", "/api/v1/packages", in("Mine", map[string]any{}))
	b.must(403, "PUT", path, in("Mine", map[string]any{}))
	b.must(403, "DELETE", path, nil)

	acc := e.createAccount(owner.ID)
	base := "/api/v1/accounts/" + acc.ID.String()
	b.must(403, "PUT", base+"/package", map[string]any{"package_id": id})
	refused(a, "package_not_found", "PUT", base+"/package", map[string]any{"package_id": uuid.NewString()})
	refused(a, "package_not_found", "PUT", base+"/package", map[string]any{"package_id": "x"})
	if r := a.must(202, "PUT", base+"/package", map[string]any{"package_id": id}); r["account"].(map[string]any)["package_id"] != id {
		t.Fatalf("assign %v", r)
	}

	// What the owner sees, and where they are stopped.
	u := b.must(200, "GET", base+"/usage", nil)
	if u["package"] != name || u["sites"].(map[string]any)["limit"] != 1.0 || u["mailboxes"].(map[string]any)["limit"] != 0.0 {
		t.Fatalf("usage %v", u)
	}
	refused(b, "db_limit_reached", "POST", base+"/databases", map[string]any{"name": "app"})
	b.must(202, "POST", base+"/sites", map[string]any{"domain": uniqueDomain(), "php_version": ""})
	e.finishJob(acc.ID)
	refused(b, "site_limit_reached", "POST", base+"/sites", map[string]any{"domain": uniqueDomain(), "php_version": ""})
	if u := b.must(200, "GET", base+"/usage", nil); u["sites"].(map[string]any)["used"] != 1.0 {
		t.Fatalf("usage %v", u)
	}

	// More sites need nothing from the server; memory and disk do.
	if r := a.must(200, "PUT", path, in(name, map[string]any{"sites": 2, "mailboxes": 0, "databases": 0, "apps": 0, "disk_mb": 500})); r["job"] != nil || r["package"].(map[string]any)["accounts"] != 1.0 {
		t.Fatalf("update %v", r)
	}
	b.must(202, "POST", base+"/sites", map[string]any{"domain": uniqueDomain(), "php_version": ""})
	e.finishJob(acc.ID)
	if r := a.must(200, "PUT", path, in(name, map[string]any{"sites": 2, "disk_mb": 700, "memory_mb": 512})); r["job"] == nil {
		t.Fatalf("update %v", r)
	}

	// The job: a suspended account stays so, a busy one is waited for, and
	// one whose last change failed is left alone.
	other, suspended, failed := e.createAccount(owner.ID), e.createAccount(owner.ID), e.createAccount(owner.ID)
	for _, x := range []sqlc.HostingAccount{other, suspended, failed} {
		a.must(202, "PUT", "/api/v1/accounts/"+x.ID.String()+"/package", map[string]any{"package_id": id})
	}
	state := func(x sqlc.HostingAccount, status, desired string) {
		t.Helper()
		if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: x.ID, Status: status, DesiredStatus: desired}); err != nil {
			t.Fatal(err)
		}
	}
	state(other, jobs.AccountProvisioning, jobs.DesireActive)
	state(suspended, jobs.AccountSuspended, jobs.DesireSuspended)
	state(failed, jobs.AccountError, jobs.DesireActive)
	time.AfterFunc(time.Second, func() {
		_, _ = e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: other.ID, Status: jobs.AccountActive, DesiredStatus: jobs.DesireActive})
	})
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &jobs.Worker{Pool: e.pool, Q: e.q, Redis: e.rdb, Agent: startFakeAgent(t, agent), Keys: e.keys, Audit: audit.New(e.pool, quiet), Log: quiet}
	job, err := e.q.CreateJob(ctx, sqlc.CreateJobParams{OwnerID: admin.ID, Kind: jobs.TypeLimitsApply})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"job_id": job.ID, "package_id": id})
	if err := w.Mux().ProcessTask(ctx, asynq.NewTask(jobs.TypeLimitsApply, payload)); err != nil {
		t.Fatal(err)
	}
	if j, _ := e.q.GetJob(ctx, job.ID); j.Status != "succeeded" {
		t.Fatalf("job %s: %s", j.Status, e.jobLog(job.ID.String()))
	}
	for _, c := range []struct {
		acc    sqlc.HostingAccount
		status string
		disk   uint64
		memory uint32
	}{{acc, "active", 700, 512}, {other, "active", 700, 512}, {suspended, "suspended", 700, 512}, {failed, "error", 0, 0}} {
		disk, memory := agent.of(c.acc.Name)
		got, err := e.q.GetHostingAccount(ctx, c.acc.ID)
		if err != nil || got.Status != c.status || disk != c.disk || memory != c.memory {
			t.Errorf("%s: %s disk %d memory %d, want %+v (%v)", c.acc.Name, got.Status, disk, memory, c, err)
		}
	}

	// In use it stays; without it the server's own limits are back.
	refused(a, "package_in_use", "DELETE", path, nil)
	for _, x := range []sqlc.HostingAccount{acc, other, suspended, failed} {
		a.must(202, "PUT", "/api/v1/accounts/"+x.ID.String()+"/package", map[string]any{"package_id": ""})
	}
	if u := b.must(200, "GET", base+"/usage", nil); u["package"] != "" || u["sites"].(map[string]any)["limit"] != 200.0 {
		t.Fatalf("usage %v", u)
	}
	a.must(204, "DELETE", path, nil)
	a.must(404, "PUT", path, in(name, map[string]any{}))
}

func TestAccountCreatedWithPackage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, email := e.createUser(authz.RoleAdmin)
	a := e.browser()
	a.login(email)
	pkg := a.must(201, "POST", "/api/v1/packages", map[string]any{"name": "Pkg " + uuid.NewString()[:8], "limits": map[string]any{"sites": 3}})["id"].(string)
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, "DELETE FROM packages WHERE id = $1", pkg) })
	if _, r := a.do("POST", "/api/v1/accounts", map[string]any{"name": "t" + uuid.NewString()[:8], "package_id": uuid.NewString()}); r["detail"] != "package_not_found" {
		t.Fatalf("unknown package %v", r)
	}
	r := a.must(202, "POST", "/api/v1/accounts", map[string]any{"name": "t" + uuid.NewString()[:8], "package_id": pkg})["account"].(map[string]any)
	id := uuid.MustParse(r["id"].(string))
	t.Cleanup(func() { _ = e.q.DeleteHostingAccount(ctx, id) })
	acc, err := e.q.GetHostingAccount(ctx, id)
	if err != nil || acc.PackageID == nil || acc.PackageID.String() != pkg || string(acc.Limits) != `{"sites": 3}` {
		t.Fatalf("%s %v %v", acc.Limits, acc.PackageID, err)
	}
}
