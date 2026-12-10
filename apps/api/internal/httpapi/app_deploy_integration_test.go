//go:build integration

package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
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
	hostKey   string // returned by SSH builds without a pinned key
	builds    []*agentv1.BuildReleaseRequest
	starts    []*agentv1.StartAppReleaseRequest
	stops     []*agentv1.StopAppRequest
	edges     [][]*agentv1.EdgeHost
	removed   []*agentv1.RemoveAppRequest
	prunes    [][]string
	logReqs   []*agentv1.AppLogsRequest
}

func (f *fakeDeployAgent) AppLogs(r *agentv1.AppLogsRequest, st grpc.ServerStreamingServer[agentv1.AppLogsResponse]) error {
	f.mu.Lock()
	f.logReqs = append(f.logReqs, r)
	f.mu.Unlock()
	_ = st.Send(&agentv1.AppLogsResponse{Text: "listening on 8080", UnixNano: 1_765_353_600_123_000_000})
	return st.Send(&agentv1.AppLogsResponse{Stderr: true, Text: "warn: slow"})
}

func (f *fakeDeployAgent) PruneReleases(_ context.Context, r *agentv1.PruneReleasesRequest) (*agentv1.PruneReleasesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prunes = append(f.prunes, r.GetKeep())
	return &agentv1.PruneReleasesResponse{Removed: 1}, nil
}

func (f *fakeDeployAgent) BuildRelease(r *agentv1.BuildReleaseRequest, st grpc.ServerStreamingServer[agentv1.BuildReleaseResponse]) error {
	f.mu.Lock()
	f.builds = append(f.builds, r)
	fail, hostKey := f.failBuild, f.hostKey
	f.mu.Unlock()
	if len(r.GetDeployKey()) == 0 || r.GetGitHostKey() != "" {
		hostKey = ""
	}
	_ = st.Send(&agentv1.BuildReleaseResponse{Item: &agentv1.BuildReleaseResponse_Line{Line: &agentv1.BuildLine{Step: agentv1.BuildStep_BUILD_STEP_BUILD, Text: "added 12 packages"}}})
	if fail {
		return status.Error(codes.Aborted, "build_failed")
	}
	return st.Send(&agentv1.BuildReleaseResponse{Item: &agentv1.BuildReleaseResponse_Result{
		Result: &agentv1.BuildResult{CommitSha: strings.Repeat("ab", 20), CommitMessage: "Add checkout", GitHostKey: hostKey},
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
		Pool: e.pool, Q: e.q, Redis: e.rdb, Agent: startFakeAgent(e.t, agent), Keys: e.keys,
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
	// The health check asks as the app's domain (Django's ALLOWED_HOSTS).
	if agent.starts[0].GetHostPort() != uint32(portA) || agent.starts[0].GetStartCmd() != "npm start" || //nolint:gosec // test
		agent.starts[0].GetHealthHost() != domain {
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

	rel1, rel2 := rel[3].(map[string]any)["id"].(string), rel[2].(map[string]any)["id"].(string)

	// 5. Environment variables: sealed, names only, and saving restarts
	// the live release (2, on B) on port A with them.
	if c, r := b.do("PUT", "/api/v1/apps/"+id+"/env", map[string]any{"vars": []any{map[string]any{"name": "PORT", "value": "1"}}}); c != 422 || r["detail"] != "invalid_env" {
		t.Fatalf("PORT: %d %v", c, r)
	}
	if c, r := b.do("PUT", "/api/v1/apps/"+id+"/env", map[string]any{"vars": []any{map[string]any{"name": "NEW"}}}); c != 422 || r["detail"] != "env_value_required" {
		t.Fatalf("no value: %d %v", c, r)
	}
	envOut := b.must(200, "PUT", "/api/v1/apps/"+id+"/env", map[string]any{"vars": []any{
		map[string]any{"name": "DATABASE_URL", "value": "mysql://secret-pw@db/shop"},
		map[string]any{"name": "NODE_ENV", "value": "staging"},
	}})
	restart, _ := envOut["job"].(map[string]any)
	if restart == nil || len(envOut["items"].([]any)) != 2 {
		t.Fatalf("env = %v", envOut)
	}
	listed := b.must(200, "GET", "/api/v1/apps/"+id+"/env", nil)
	if raw, _ := json.Marshal(listed); strings.Contains(string(raw), "secret-pw") {
		t.Fatalf("value returned: %s", raw)
	}
	var sealed []byte
	if err := e.pool.QueryRow(ctx, "SELECT value_sealed FROM app_env WHERE app_id = $1 AND name = 'DATABASE_URL'", id).Scan(&sealed); err != nil ||
		strings.Contains(string(sealed), "secret-pw") {
		t.Fatalf("stored in the clear (%v)", err)
	}
	nBuilds := len(agent.builds)
	e.runAppJob(agent, jobs.TypeAppDeploy, restart, acc.ID, map[string]any{"app_id": id, "release_id": rel2, "mode": jobs.ModeRestart})
	st := agent.starts[len(agent.starts)-1]
	envs := map[string]string{}
	for _, v := range st.GetEnv() {
		envs[v.GetName()] = v.GetValue()
	}
	if st.GetReleaseId() != rel2 || st.GetHostPort() != uint32(portA) || envs["DATABASE_URL"] != "mysql://secret-pw@db/shop" || len(agent.builds) != nBuilds { //nolint:gosec // test
		t.Fatalf("restart start = %v", st)
	}
	if s := agent.stops[len(agent.stops)-1]; s.GetKeepReleaseId() != rel2 || s.GetKeepPort() != uint32(portA) { //nolint:gosec // test
		t.Fatalf("restart stop = %v", s)
	}
	if h := agent.hostFor(domain); h.GetUpstreamPort() != uint32(portA) { //nolint:gosec // test
		t.Fatalf("edge after restart = %v", h)
	}
	if !strings.Contains(e.jobLog(restart["id"].(string)), "Restarting shop-api release 2") {
		t.Fatal("restart log")
	}
	// Keeping a value by leaving it out; removing a name.
	envOut = b.must(200, "PUT", "/api/v1/apps/"+id+"/env", map[string]any{"vars": []any{map[string]any{"name": "DATABASE_URL"}}})
	if items := envOut["items"].([]any); len(items) != 1 || items[0].(map[string]any)["name"] != "DATABASE_URL" {
		t.Fatalf("env = %v", envOut)
	}
	e.runAppJob(agent, jobs.TypeAppDeploy, envOut["job"].(map[string]any), acc.ID, map[string]any{"app_id": id, "release_id": rel2, "mode": jobs.ModeRestart})
	if st := agent.starts[len(agent.starts)-1]; len(st.GetEnv()) != 1 || st.GetEnv()[0].GetValue() != "mysql://secret-pw@db/shop" {
		t.Fatalf("kept value = %v", st.GetEnv())
	}
	var auditMeta string
	if err := e.pool.QueryRow(ctx, "SELECT metadata::text FROM audit_log WHERE action = 'app.env.update' AND target_id = $1 ORDER BY id DESC LIMIT 1", id).Scan(&auditMeta); err != nil ||
		strings.Contains(auditMeta, "secret-pw") || !strings.Contains(auditMeta, "NODE_ENV") {
		t.Fatalf("audit = %q (%v)", auditMeta, err)
	}

	// 6. Rollback to release 1: no build, on the free port, with the env.
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/releases/"+rel[0].(map[string]any)["id"].(string)+"/rollback", nil); r["detail"] != "release_not_available" {
		t.Fatalf("rollback to a failed release: %v", r)
	}
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/releases/"+rel2+"/rollback", nil); r["detail"] != "release_not_available" {
		t.Fatalf("rollback to the live release: %v", r)
	}
	out = b.must(202, "POST", "/api/v1/apps/"+id+"/releases/"+rel1+"/rollback", nil)
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, map[string]any{"app_id": id, "release_id": rel1, "mode": jobs.ModeRollback})
	if st := agent.starts[len(agent.starts)-1]; st.GetReleaseId() != rel1 || len(agent.builds) != nBuilds || len(st.GetEnv()) != 1 {
		t.Fatalf("rollback start = %v", st)
	}
	if got := b.must(200, "GET", "/api/v1/apps/"+id, nil); got["current_release_id"] != rel1 || got["status"] != "running" {
		t.Fatalf("after rollback = %v", got)
	}

	// 7. Pruning keeps the live release and the newest four others.
	for n := 5; n <= 9; n++ {
		if _, err := e.pool.Exec(ctx, "INSERT INTO app_releases (app_id, number, status, commit_sha) VALUES ($1, $2, 'retired', $3)",
			id, n, strings.Repeat("ef", 20)); err != nil {
			t.Fatal(err)
		}
	}
	envOut = b.must(200, "PUT", "/api/v1/apps/"+id+"/env", map[string]any{"vars": []any{}})
	e.runAppJob(agent, jobs.TypeAppDeploy, envOut["job"].(map[string]any), acc.ID, map[string]any{"app_id": id, "release_id": rel1, "mode": jobs.ModeRestart})
	keep := agent.prunes[len(agent.prunes)-1]
	if len(keep) != 5 || keep[0] != rel1 {
		t.Fatalf("kept %v", keep)
	}
	var pruned []int32
	rows, _ := e.pool.Query(ctx, "SELECT number FROM app_releases WHERE app_id = $1 AND status = 'pruned' ORDER BY number", id)
	for rows.Next() {
		var n int32
		_ = rows.Scan(&n)
		pruned = append(pruned, n)
	}
	rows.Close()
	if len(pruned) != 2 || pruned[0] != 2 || pruned[1] != 5 {
		t.Fatalf("pruned = %v", pruned)
	}
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/releases/"+rel2+"/rollback", nil); r["detail"] != "release_not_available" {
		t.Fatalf("rollback to a pruned release: %v", r)
	}

	// Someone else cannot deploy, roll back, see releases or variables.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	ob.must(404, "GET", "/api/v1/apps/"+id+"/releases", nil)
	ob.must(404, "GET", "/api/v1/apps/"+id+"/env", nil)
	ob.must(404, "PUT", "/api/v1/apps/"+id+"/env", map[string]any{"vars": []any{}})
	ob.must(404, "POST", "/api/v1/apps/"+id+"/releases/"+rel1+"/rollback", nil)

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

// dialWS opens a WebSocket on path; it returns the HTTP status when the
// handshake is refused.
func (b *browser) dialWS(path, origin string) (*websocket.Conn, int) {
	b.e.t.Helper()
	u := strings.Replace(b.e.srv.URL, "https://", "wss://", 1) + path
	h := http.Header{}
	h.Set("Origin", origin)
	h.Set("X-Forwarded-For", b.ip)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: b.c, HTTPHeader: h}) //nolint:bodyclose // closed below when refused; the library owns it otherwise
	if err != nil {
		if res == nil {
			b.e.t.Fatal(err)
		}
		_ = res.Body.Close()
		return nil, res.StatusCode
	}
	b.e.t.Cleanup(func() { _ = c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

// readAll reads JSON messages until the server closes the socket.
func readAll(t *testing.T, c *websocket.Conn) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out []map[string]any
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return out
		}
		var m map[string]any
		if json.Unmarshal(b, &m) != nil {
			t.Fatalf("not JSON: %q", b)
		}
		out = append(out, m)
	}
}

func TestAppLogs(t *testing.T) {
	agent := &fakeDeployAgent{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	if _, err := e.pool.Exec(context.Background(), "UPDATE hosting_accounts SET runtime_state = 'running' WHERE id = $1", acc.ID); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	b.login(email)
	app := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", appBodyFor("log-app"))
	id := app["id"].(string)
	path := "/api/v1/apps/" + id + "/logs"
	path = strings.Replace(path, "/api/v1/", "/ws/v1/", 1)

	// Not deployed yet.
	c, st := b.dialWS(path, e.origin)
	if st != http.StatusSwitchingProtocols {
		t.Fatalf("dial: %d", st)
	}
	if ms := readAll(t, c); len(ms) != 1 || ms[0]["type"] != "error" || ms[0]["code"] != "app_not_running" {
		t.Fatalf("before deploy: %v", ms)
	}

	out := b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, map[string]any{"app_id": id})
	c, _ = b.dialWS(path+"?tail=50", e.origin)
	ms := readAll(t, c)
	if len(ms) != 4 || ms[0]["type"] != "ready" || ms[0]["release"].(float64) != 1 ||
		ms[1]["stream"] != "out" || ms[1]["text"] != "listening on 8080" || ms[1]["t"].(float64) != 1_765_353_600_123 ||
		ms[2]["stream"] != "err" || ms[2]["t"] != nil || ms[3]["type"] != "end" {
		t.Fatalf("logs = %v", ms)
	}
	r := agent.logReqs[len(agent.logReqs)-1]
	var port int32
	if err := e.pool.QueryRow(context.Background(), "SELECT port_a FROM apps WHERE id = $1", id).Scan(&port); err != nil {
		t.Fatal(err)
	}
	got := b.must(200, "GET", "/api/v1/apps/"+id, nil)
	if r.GetReleaseId() != got["current_release_id"] || r.GetPort() != uint32(port) || r.GetTail() != 50 || !r.GetFollow() || //nolint:gosec // test
		r.GetApp().GetName() != "log-app" {
		t.Fatalf("agent request = %v", r)
	}

	// Refused: a foreign origin, a bad tail, someone else.
	if _, st := b.dialWS(path, "https://evil.example"); st != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", st)
	}
	if _, st := b.dialWS(path+"?tail=5000", e.origin); st != http.StatusUnprocessableEntity {
		t.Fatalf("tail: %d", st)
	}
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	if _, st := ob.dialWS(path, e.origin); st != http.StatusNotFound {
		t.Fatalf("other user: %d", st)
	}
	if _, st := e.browser().dialWS(path, e.origin); st != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", st)
	}
}
