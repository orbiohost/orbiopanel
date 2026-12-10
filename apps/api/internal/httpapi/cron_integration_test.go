//go:build integration

package httpapi

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// fakeCron keeps each account's crontab and serves recorded runs. The
// agent's own tests run real jobs in real containers.
type fakeCron struct {
	agentv1.UnimplementedAgentServiceServer
	mu      sync.Mutex
	tabs    map[string][]*agentv1.CronJob // account -> jobs
	runs    map[string][]*agentv1.CronRun // job id -> runs
	since   map[string]int64              // job id -> last since asked for
	failAll bool
}

func newFakeCron() *fakeCron {
	return &fakeCron{tabs: map[string][]*agentv1.CronJob{}, runs: map[string][]*agentv1.CronRun{}, since: map[string]int64{}}
}

func (f *fakeCron) WriteCrontab(_ context.Context, r *agentv1.WriteCrontabRequest) (*agentv1.WriteCrontabResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAll {
		return nil, status.Error(codes.FailedPrecondition, "runtime_unavailable")
	}
	f.tabs[r.GetAccount().GetName()] = r.GetJobs()
	return &agentv1.WriteCrontabResponse{Changed: true}, nil
}

func (f *fakeCron) CronRunResults(_ context.Context, r *agentv1.CronRunResultsRequest) (*agentv1.CronRunResultsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAll {
		return nil, status.Error(codes.Unavailable, "down")
	}
	f.since[r.GetJobId()] = r.GetSinceUnixNano()
	out := &agentv1.CronRunResultsResponse{}
	for _, run := range f.runs[r.GetJobId()] {
		if run.GetStartedUnixNano() >= r.GetSinceUnixNano() {
			out.Runs = append(out.Runs, run)
		}
	}
	return out, nil
}

func (f *fakeCron) tab(account string) []*agentv1.CronJob {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tabs[account]
}

func TestCronLifecycle(t *testing.T) {
	agent := newFakeCron()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/cron"

	p := b.must(200, "POST", "/api/v1/cron/preview", map[string]any{"schedule": "30 9 * * MON-fri"})
	if p["schedule"] != "30 9 * * 1-5" || len(p["next_runs"].([]any)) != 3 {
		t.Fatalf("preview = %v", p)
	}
	if _, r := b.do("POST", "/api/v1/cron/preview", map[string]any{"schedule": "0 0 30 2 *"}); r["detail"] != "cron_schedule_never_runs" {
		t.Fatalf("never runs = %v", r)
	}

	j := b.must(201, "POST", base, map[string]any{"schedule": " */15  *  * * * ", "command": "  curl -fsS https://example.com/hook?token=SECRET-TOKEN  "})
	if j["schedule"] != "*/15 * * * *" || j["command"] != "curl -fsS https://example.com/hook?token=SECRET-TOKEN" ||
		j["enabled"] != true || len(j["next_runs"].([]any)) != 3 {
		t.Fatalf("created %v", j)
	}
	jobID := j["id"].(string)
	if tab := agent.tab(acc.Name); len(tab) != 1 || tab[0].GetId() != jobID || tab[0].GetSchedule() != "*/15 * * * *" {
		t.Fatalf("crontab = %v", tab)
	}
	off := b.must(201, "POST", base, map[string]any{"schedule": "@daily", "command": "true", "enabled": false})
	if len(off["next_runs"].([]any)) != 0 {
		t.Fatalf("a job that is off has next runs: %v", off)
	}
	if tab := agent.tab(acc.Name); len(tab) != 1 {
		t.Fatalf("a job that is off is in the crontab: %v", tab)
	}
	b.must(200, "PATCH", "/api/v1/cron/"+off["id"].(string), map[string]any{"enabled": true, "schedule": "0 3 * * sun"})
	if tab := agent.tab(acc.Name); len(tab) != 2 {
		t.Fatalf("crontab after turning on = %v", tab)
	}

	for want, req := range map[string]map[string]any{
		"invalid_cron_schedule":    {"schedule": "* * * * * *", "command": "true"},
		"cron_schedule_never_runs": {"schedule": "0 0 31 2 *", "command": "true"},
		"invalid_cron_command":     {"schedule": "* * * * *", "command": "true\n* * * * * id"},
	} {
		if _, r := b.do("POST", base, req); r["detail"] != want {
			t.Errorf("%v: %v", req, r)
		}
	}
	if _, r := b.do("PATCH", "/api/v1/cron/"+jobID, map[string]any{"schedule": "@reboot"}); r["detail"] != "invalid_cron_schedule" {
		t.Errorf("patch with bad schedule = %v", r)
	}

	list := b.must(200, "GET", base, nil)
	if items := list["items"].([]any); len(items) != 2 || list["timezone"] != "UTC" || list["limit"] != float64(50) {
		t.Fatalf("list = %v", list)
	}

	b.must(204, "DELETE", "/api/v1/cron/"+off["id"].(string), nil)
	if tab := agent.tab(acc.Name); len(tab) != 1 || tab[0].GetId() != jobID {
		t.Fatalf("crontab after delete = %v", tab)
	}
	b.must(404, "DELETE", "/api/v1/cron/"+off["id"].(string), nil)

	for _, a := range []string{"cron.create", "cron.update"} {
		if e.auditCount(a, jobID) < 1 && e.auditCount(a, off["id"].(string)) < 1 {
			t.Errorf("audit %s missing", a)
		}
	}
	if e.auditCount("cron.delete", off["id"].(string)) != 1 {
		t.Error("audit cron.delete missing")
	}
	// The command (and the token in it) is not in the audit log.
	var leaked int
	if err := e.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM audit_log WHERE metadata::text LIKE '%SECRET-TOKEN%'").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("command in the audit log: %d %v", leaked, err)
	}
}

func TestCronRunsAndFailureNotice(t *testing.T) {
	agent := newFakeCron()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	j := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/cron",
		map[string]any{"schedule": "* * * * *", "command": "php backup.php", "notify_on_failure": true})
	jobID := j["id"].(string)

	now := time.Now()
	ns := func(d time.Duration) int64 { return now.Add(d).UnixNano() }
	agent.mu.Lock()
	agent.runs[jobID] = []*agentv1.CronRun{
		{StartedUnixNano: ns(-3 * time.Minute), FinishedUnixNano: ns(-3*time.Minute + time.Second), ExitCode: 0, Output: []byte("ok\n")},
		{StartedUnixNano: ns(-2 * time.Minute), FinishedUnixNano: ns(-2*time.Minute + time.Second), ExitCode: 2,
			Output: []byte("bad \xff byte and NUL \x00 here"), OutputTruncated: true},
		{StartedUnixNano: ns(-time.Minute), Output: []byte("working")},
		{StartedUnixNano: ns(-3 * time.Hour), Output: []byte("cut off")},
	}
	agent.mu.Unlock()

	runs := b.must(200, "GET", "/api/v1/cron/"+jobID+"/runs", nil)["items"].([]any)
	if len(runs) != 4 {
		t.Fatalf("runs = %v", runs)
	}
	want := []string{"running", "failed", "succeeded", "interrupted"} // newest first
	for i, r := range runs {
		if got := r.(map[string]any)["status"]; got != want[i] {
			t.Errorf("run %d status = %v, want %s", i, got, want[i])
		}
	}
	failed := runs[1].(map[string]any)
	if failed["exit_code"] != float64(2) || failed["output_truncated"] != true || failed["output"] != "bad � byte and NUL  here" {
		t.Errorf("failed run = %v", failed)
	}

	notices := func() int {
		var n int
		if err := e.pool.QueryRow(context.Background(),
			"SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'cron'", owner.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if notices() != 1 {
		t.Fatalf("failure notices = %d, want 1", notices())
	}

	// The running run finishes and fails too: recorded, but the notice
	// waits an hour.
	agent.mu.Lock()
	agent.runs[jobID][2].FinishedUnixNano, agent.runs[jobID][2].ExitCode = ns(0), 1
	agent.mu.Unlock()
	runs = b.must(200, "GET", "/api/v1/cron/"+jobID+"/runs", nil)["items"].([]any)
	if runs[0].(map[string]any)["status"] != "failed" || runs[0].(map[string]any)["output"] != "working" {
		t.Errorf("finished run = %v", runs[0])
	}
	if notices() != 1 {
		t.Errorf("failure notices = %d, want still 1", notices())
	}
	// The next read starts at the oldest recent run without a result
	// (none now), else just after the newest.
	agent.mu.Lock()
	since := agent.since[jobID]
	agent.mu.Unlock()
	if since != ns(-time.Minute) {
		t.Errorf("since = %d, want the running run's start %d", since, ns(-time.Minute))
	}
	last := b.must(200, "GET", "/api/v1/accounts/"+acc.ID.String()+"/cron", nil)["items"].([]any)[0].(map[string]any)["last_run"].(map[string]any)
	if last["status"] != "failed" || last["output"] != nil {
		t.Errorf("last run in the list = %v", last)
	}

	// Only the newest 20 runs are kept.
	agent.mu.Lock()
	for i := range 25 {
		agent.runs[jobID] = append(agent.runs[jobID], &agentv1.CronRun{
			StartedUnixNano: ns(time.Duration(i+1) * time.Second), FinishedUnixNano: ns(time.Duration(i+1)*time.Second + 1), ExitCode: 0,
		})
	}
	agent.mu.Unlock()
	if runs := b.must(200, "GET", "/api/v1/cron/"+jobID+"/runs", nil)["items"].([]any); len(runs) != 20 {
		t.Errorf("kept %d runs, want 20", len(runs))
	}
	var stored int
	if err := e.pool.QueryRow(context.Background(), "SELECT count(*) FROM cron_runs WHERE cron_job_id = $1", uuid.MustParse(jobID)).Scan(&stored); err != nil || stored != 20 {
		t.Errorf("stored %d runs, want 20 (%v)", stored, err)
	}

	// When the agent is down the recorded runs are still shown.
	agent.mu.Lock()
	agent.failAll = true
	agent.mu.Unlock()
	if runs := b.must(200, "GET", "/api/v1/cron/"+jobID+"/runs", nil)["items"].([]any); len(runs) != 20 {
		t.Errorf("agent down: %d runs", len(runs))
	}
}

func TestCronAccessAndRollback(t *testing.T) {
	agent := newFakeCron()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/cron"
	j := b.must(201, "POST", base, map[string]any{"schedule": "@hourly", "command": "true"})
	jobID := j["id"].(string)

	// Someone else's account and jobs do not exist for another user.
	_, otherEmail := e.createUser(authz.RoleUser)
	o := e.browser()
	o.login(otherEmail)
	o.must(404, "GET", base, nil)
	o.must(404, "POST", base, map[string]any{"schedule": "@hourly", "command": "true"})
	o.must(404, "PATCH", "/api/v1/cron/"+jobID, map[string]any{"enabled": false})
	o.must(404, "DELETE", "/api/v1/cron/"+jobID, nil)
	o.must(404, "GET", "/api/v1/cron/"+jobID+"/runs", nil)

	// If the agent refuses, nothing is stored and the crontab is unchanged.
	agent.mu.Lock()
	agent.failAll = true
	agent.mu.Unlock()
	if code, r := b.do("POST", base, map[string]any{"schedule": "@daily", "command": "true"}); code != 503 || r["detail"] != "runtime_unavailable" {
		t.Fatalf("agent refused: %d %v", code, r)
	}
	b.must(503, "PATCH", "/api/v1/cron/"+jobID, map[string]any{"enabled": false})
	agent.mu.Lock()
	agent.failAll = false
	agent.mu.Unlock()
	list := b.must(200, "GET", base, nil)["items"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["enabled"] != true {
		t.Fatalf("stored despite the refusal: %v", list)
	}

	// A suspended account's jobs can be read but not changed.
	if _, err := e.q.SetHostingAccountState(context.Background(), sqlc.SetHostingAccountStateParams{
		ID: acc.ID, Status: "suspended", DesiredStatus: "suspended",
	}); err != nil {
		t.Fatal(err)
	}
	b.must(200, "GET", base, nil)
	if _, r := b.do("PATCH", "/api/v1/cron/"+jobID, map[string]any{"enabled": false}); r["detail"] != "account_suspended" {
		t.Errorf("suspended = %v", r)
	}
	if !strings.Contains(agent.tab(acc.Name)[0].GetSchedule(), "@hourly") {
		t.Errorf("crontab = %v", agent.tab(acc.Name))
	}
}
