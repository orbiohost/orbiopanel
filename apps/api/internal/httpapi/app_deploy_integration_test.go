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

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
)

// fakeDeployAgent builds and starts releases; failBuild or unhealthy make
// the next deploy fail there.
type fakeDeployAgent struct {
	fakeApps
	mu        sync.Mutex
	failBuild bool
	unhealthy bool
	builds    []*agentv1.BuildReleaseRequest
	starts    []*agentv1.StartAppReleaseRequest
	stops     []*agentv1.StopAppRequest
	edges     [][]*agentv1.EdgeHost
	removed   []*agentv1.RemoveAppRequest
}

func (f *fakeDeployAgent) BuildRelease(r *agentv1.BuildReleaseRequest, st grpc.ServerStreamingServer[agentv1.BuildReleaseResponse]) error {
	f.mu.Lock()
	f.builds = append(f.builds, r)
	fail := f.failBuild
	f.mu.Unlock()
	_ = st.Send(&agentv1.BuildReleaseResponse{Item: &agentv1.BuildReleaseResponse_Line{Line: &agentv1.BuildLine{Step: agentv1.BuildStep_BUILD_STEP_BUILD, Text: "added 12 packages"}}})
	if fail {
		return status.Error(codes.Aborted, "build_failed")
	}
	return st.Send(&agentv1.BuildReleaseResponse{Item: &agentv1.BuildReleaseResponse_Result{
		Result: &agentv1.BuildResult{CommitSha: strings.Repeat("ab", 20), CommitMessage: "Add checkout"},
	}})
}

func (f *fakeDeployAgent) StartAppRelease(_ context.Context, r *agentv1.StartAppReleaseRequest) (*agentv1.StartAppReleaseResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, r)
	if f.unhealthy {
		return &agentv1.StartAppReleaseResponse{Reason: "status 500", LogTail: []string{"Error: no DATABASE_URL"}}, nil
	}
	return &agentv1.StartAppReleaseResponse{Healthy: true}, nil
}

func (f *fakeDeployAgent) StopApp(_ context.Context, r *agentv1.StopAppRequest) (*agentv1.StopAppResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, r)
	return &agentv1.StopAppResponse{Removed: 1}, nil
}

func (f *fakeDeployAgent) RemoveApp(_ context.Context, r *agentv1.RemoveAppRequest) (*agentv1.RemoveAppResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, r)
	return &agentv1.RemoveAppResponse{Removed: true}, nil
}

func (f *fakeDeployAgent) ApplyEdge(_ context.Context, r *agentv1.ApplyEdgeRequest) (*agentv1.ApplyEdgeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edges = append(f.edges, r.GetHosts())
	return &agentv1.ApplyEdgeResponse{Changed: true, Hosts: uint32(len(r.GetHosts()))}, nil //nolint:gosec // test
}

// hostFor finds name in the last edge apply.
func (f *fakeDeployAgent) hostFor(name string) *agentv1.EdgeHost {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.edges) == 0 {
		return nil
	}
	for _, h := range f.edges[len(f.edges)-1] {
		if h.GetName() == name {
			return h
		}
	}
	return nil
}

// runAppJob runs a queued app job the way the worker does.
func (e *env) runAppJob(agent agentv1.AgentServiceServer, kind string, job map[string]any, accountID uuid.UUID, app map[string]any) {
	e.t.Helper()
	w := &jobs.Worker{
		Pool: e.pool, Q: e.q, Redis: e.rdb, Agent: startFakeAgent(e.t, agent),
		Audit: audit.New(e.pool, slog.New(slog.NewTextHandler(io.Discard, nil))),
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	b, _ := json.Marshal(map[string]any{"job_id": job["id"], "account_id": accountID, "app": app})
	if err := w.Mux().ProcessTask(context.Background(), asynq.NewTask(kind, b)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) jobLog(id string) string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), "SELECT line FROM job_logs WHERE job_id = $1 ORDER BY id", id)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l string
		_ = rows.Scan(&l)
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func TestAppDeploy(t *testing.T) {
	agent := &fakeDeployAgent{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, "UPDATE hosting_accounts SET runtime_state = 'running' WHERE id = $1", acc.ID); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	b.login(email)
	app := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", appBodyFor("shop-api"))
	id := app["id"].(string)
	appRef := map[string]any{"app_id": id}

	// A domain before the first deploy answers 503 (suspended).
	domain := uniqueDomain()
	d := b.must(202, "POST", "/api/v1/apps/"+id+"/domains", map[string]any{"name": domain})
	e.runAppJob(agent, jobs.TypeAppEdge, d["job"].(map[string]any), acc.ID, appRef)
	if h := agent.hostFor(domain); h == nil || !h.GetSuspended() {
		t.Fatalf("edge host before deploy = %v", h)
	}
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/domains", map[string]any{"name": domain}); r["detail"] != "domain_taken" {
		t.Fatalf("same domain twice: %v", r)
	}
	if c, r := b.do("POST", "/api/v1/apps/"+id+"/deploy", map[string]any{"commit": "HEAD"}); c != 422 || r["detail"] != "invalid_commit" {
		t.Fatalf("bad commit: %d %v", c, r)
	}

	// 1. A good deploy goes live on port A and routes the domain there.
	out := b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	if out["app"].(map[string]any)["status"] != "deploying" {
		t.Fatalf("deploy = %v", out)
	}
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/deploy", map[string]any{}); r["detail"] != "app_busy" {
		t.Fatalf("second deploy: %v", r)
	}
	job := out["job"].(map[string]any)
	e.runAppJob(agent, jobs.TypeAppDeploy, job, acc.ID, appRef)
	got := b.must(200, "GET", "/api/v1/apps/"+id, nil)
	if got["status"] != "running" || got["current_release_id"] == nil {
		t.Fatalf("after deploy = %v", got)
	}
	var portA, portB int32
	if err := e.pool.QueryRow(ctx, "SELECT port_a, port_b FROM apps WHERE id = $1", id).Scan(&portA, &portB); err != nil {
		t.Fatal(err)
	}
	br := agent.builds[0]
	if br.GetGitUrl() != "https://github.com/acme/shop-api.git" || br.GetGitBranch() != "main" || br.GetApp().GetName() != "shop-api" ||
		br.GetApp().GetAccount().GetName() != acc.Name || br.GetRuntimeVersion() != "24" {
		t.Fatalf("build request = %v", br)
	}
	if agent.starts[0].GetHostPort() != uint32(portA) || agent.starts[0].GetStartCmd() != "npm start" { //nolint:gosec // test
		t.Fatalf("start = %v", agent.starts[0])
	}
	if h := agent.hostFor(domain); h == nil || h.GetSuspended() || h.GetUpstreamPort() != uint32(portA) { //nolint:gosec // test
		t.Fatalf("edge host after deploy = %v", h)
	}
	if k := agent.stops[len(agent.stops)-1].GetKeepReleaseId(); k != got["current_release_id"] {
		t.Fatalf("stop kept %q", k)
	}
	log := e.jobLog(job["id"].(string))
	for _, want := range []string{"[build] added 12 packages", "Release 1 built from abababababab", "is live: release 1"} {
		if !strings.Contains(log, want) {
			t.Errorf("job log lacks %q:\n%s", want, log)
		}
	}

	// 2. The next release starts on port B, next to the live one.
	out = b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{"commit": strings.Repeat("cd", 20)})
	// (The test hands the job its payload itself: the queue holds the same.)
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, map[string]any{"app_id": id, "commit": strings.Repeat("cd", 20)})
	if agent.starts[1].GetHostPort() != uint32(portB) || agent.builds[1].GetCommit() != strings.Repeat("cd", 20) { //nolint:gosec // test
		t.Fatalf("second start = %v (ports %d, %d)", agent.starts[1], portA, portB)
	}
	if h := agent.hostFor(domain); h.GetUpstreamPort() != uint32(portB) { //nolint:gosec // test
		t.Fatalf("edge host after 2nd deploy = %v", h)
	}

	// 3. An unhealthy release leaves release 2 serving.
	agent.unhealthy = true
	out = b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	job = out["job"].(map[string]any)
	e.runAppJob(agent, jobs.TypeAppDeploy, job, acc.ID, appRef)
	if !strings.Contains(e.jobLog(job["id"].(string)), "[app] Error: no DATABASE_URL") {
		t.Fatal("log tail not in the job log")
	}
	// 4. So does a failed build.
	agent.unhealthy, agent.failBuild = false, true
	out = b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, appRef)

	rel := b.must(200, "GET", "/api/v1/apps/"+id+"/releases", nil)["items"].([]any)
	want := []string{"failed", "failed", "live", "retired"}
	for i, r := range rel {
		r := r.(map[string]any)
		if r["status"] != want[i] {
			t.Fatalf("releases = %v", rel)
		}
	}
	if !strings.Contains(rel[0].(map[string]any)["error"].(string), "build command failed") {
		t.Fatalf("release error = %v", rel[0])
	}
	if got := b.must(200, "GET", "/api/v1/apps/"+id, nil); got["status"] != "failed" {
		t.Fatalf("app = %v", got)
	}
	if h := agent.hostFor(domain); h.GetUpstreamPort() != uint32(portB) { //nolint:gosec // test
		t.Fatalf("edge moved after failures: %v", h)
	}

	// Someone else cannot deploy or see releases.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	ob.must(404, "GET", "/api/v1/apps/"+id+"/releases", nil)

	// Deleting removes the domain from the edge, then the app's files.
	ds := b.must(200, "GET", "/api/v1/apps/"+id+"/domains", nil)["items"].([]any)
	if len(ds) != 1 {
		t.Fatalf("domains = %v", ds)
	}
	b.must(204, "DELETE", "/api/v1/apps/"+id, nil)
	var jobID string
	if err := e.pool.QueryRow(ctx, "SELECT id FROM jobs WHERE kind = $1 AND owner_id = $2 ORDER BY created_at DESC LIMIT 1",
		jobs.TypeAppRemove, owner.ID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	e.runAppJob(agent, jobs.TypeAppRemove, map[string]any{"id": jobID}, acc.ID, map[string]any{"app_id": id, "name": "shop-api"})
	if agent.hostFor(domain) != nil || len(agent.removed) != 1 || agent.removed[0].GetApp().GetName() != "shop-api" {
		t.Fatalf("after delete: host %v, removed %v", agent.hostFor(domain), agent.removed)
	}
}
