//go:build integration

package httpapi

import (
	"context"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
)

// fakeStats answers the stats calls with counters that grow by a fixed
// amount per read, each read one minute after the last.
type fakeStats struct {
	agentv1.UnimplementedAgentServiceServer
	mu      sync.Mutex
	base    time.Time
	reads   map[string]int
	account string
	host    string
	diskB   uint64
	appID   string
	appHost string
}

func (f *fakeStats) next(kind string) (int64, uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.reads[kind]
	f.reads[kind]++
	return f.base.Add(time.Duration(n) * time.Minute).UnixNano(), uint64(n) //nolint:gosec // small
}

func (f *fakeStats) HostMetrics(context.Context, *agentv1.HostMetricsRequest) (*agentv1.HostMetricsResponse, error) {
	at, n := f.next("host")
	return &agentv1.HostMetricsResponse{
		ReadUnixNano: at, CpuBusySeconds: float64(n) * 60, CpuCount: 4, MemoryTotalBytes: 8 << 30, MemoryAvailableBytes: 6 << 30,
		Load1: 0.5, NetRxBytes: n * 6000, NetTxBytes: n * 600, DiskTotalBytes: 100 << 30, DiskUsedBytes: 40 << 30,
	}, nil
}

func (f *fakeStats) AccountMetrics(context.Context, *agentv1.AccountMetricsRequest) (*agentv1.AccountMetricsResponse, error) {
	at, n := f.next("account")
	res := &agentv1.AccountMetricsResponse{Accounts: []*agentv1.AccountUsage{
		{Account: f.account, ReadUnixNano: at, CpuSeconds: float64(n) * 30, MemoryBytes: 64 << 20, MemoryLimitBytes: 512 << 20,
			NetRxBytes: n * 60, DiskWriteBytes: n * 120},
		{Account: "nosuchacct", ReadUnixNano: at, CpuSeconds: 1},
	}}
	if f.appID != "" {
		// Container a runs all along; b starts at the third read (a deploy).
		res.Apps = append(res.Apps, &agentv1.AppUsage{
			Account: f.account, AppId: f.appID, Container: "orbio-app-a", ReadUnixNano: at, CpuSeconds: float64(n) * 30,
			MemoryBytes: 32 << 20, MemoryLimitBytes: 256 << 20, NetRxBytes: n * 60,
		}, &agentv1.AppUsage{
			// Another account's claim to the app is ignored.
			Account: "nosuchacct", AppId: f.appID, Container: "orbio-app-x", ReadUnixNano: at, CpuSeconds: 99, MemoryBytes: 1 << 30,
		})
		if n >= 2 {
			res.Apps = append(res.Apps, &agentv1.AppUsage{
				Account: f.account, AppId: f.appID, Container: "orbio-app-b", ReadUnixNano: at, CpuSeconds: 5,
				MemoryBytes: 16 << 20, MemoryLimitBytes: 256 << 20,
			})
		}
	}
	return res, nil
}

func (f *fakeStats) EdgeTraffic(context.Context, *agentv1.EdgeTrafficRequest) (*agentv1.EdgeTrafficResponse, error) {
	at, n := f.next("edge")
	return &agentv1.EdgeTrafficResponse{ReadUnixNano: at, Hosts: []*agentv1.HostTraffic{
		{Host: f.host, Requests: n * 40, ResponseBytes: n * 4000},
		{Host: "unrelated.example", Requests: 999},
		{Host: f.appHost, Requests: n * 10, ResponseBytes: n * 100},
	}}, nil
}

func (f *fakeStats) DiskUsage(_ context.Context, r *agentv1.DiskUsageRequest) (*agentv1.DiskUsageResponse, error) {
	if r.GetAccount().GetName() != f.account {
		return &agentv1.DiskUsageResponse{UsedBytes: 1, Complete: true}, nil
	}
	return &agentv1.DiskUsageResponse{UsedBytes: f.diskB, Entries: 10, Complete: true}, nil
}

func TestStatsCollectAndRead(t *testing.T) {
	agent := &fakeStats{base: time.Now().Add(-3 * time.Minute).Truncate(time.Minute).Add(time.Second), reads: map[string]int{}}
	e := newEnvWith(t, agent)
	ctx := context.Background()
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	agent.account = acc.Name
	agent.host = uniqueDomain()
	b := e.browser()
	b.login(email)
	site := b.must(202, "POST", "/api/v1/accounts/"+acc.ID.String()+"/sites", map[string]any{"domain": agent.host, "php_version": ""})
	siteID := site["site"].(map[string]any)["id"].(string)
	e.finishJob(acc.ID)
	var appID string
	if err := e.pool.QueryRow(ctx, `INSERT INTO apps (account_id, name, runtime, runtime_version, preset, git_url, git_branch, start_cmd)
		VALUES ($1, 'stats-app', 'node', '24', 'node-npm', 'https://github.com/a/b.git', 'main', 'npm start') RETURNING id`, acc.ID).Scan(&appID); err != nil {
		t.Fatal(err)
	}
	agent.appID, agent.appHost = appID, uniqueDomain()
	if _, err := e.pool.Exec(ctx, "INSERT INTO domains (app_id, name) VALUES ($1, $2)", appID, agent.appHost); err != nil {
		t.Fatal(err)
	}
	// The fake agent's host counters never go backwards; clear what the
	// dev worker may have left so the first read here has no rate.
	if _, err := e.pool.Exec(ctx, "DELETE FROM metric_counters WHERE key = 'host'"); err != nil {
		t.Fatal(err)
	}
	// Nor may the dev worker's host points for the minutes the fake
	// writes (a second point for a minute only fills empty columns).
	if _, err := e.pool.Exec(ctx, "DELETE FROM metric_points WHERE scope = 'host' AND res = 60 AND ts >= $1 AND ts < $2",
		agent.base.Truncate(time.Minute), agent.base.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}

	w := &jobs.Worker{Pool: e.pool, Q: e.q, Agent: startFakeAgent(t, agent), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for range 3 {
		if err := w.CollectStats(ctx); err != nil {
			t.Fatal(err)
		}
	}

	a := b.must(200, "GET", "/api/v1/accounts/"+acc.ID.String()+"/stats?range=1h", nil)
	pts := a["points"].([]any)
	if a["step_seconds"].(float64) != 60 || len(pts) != 3 {
		t.Fatalf("account stats = %v", a)
	}
	first, last := pts[0].(map[string]any), pts[2].(map[string]any)
	if _, ok := first["cpu_percent"]; ok || first["memory_bytes"].(float64) != 64<<20 {
		t.Fatalf("first point has a rate: %v", first)
	}
	if last["cpu_percent"].(float64) != 50 || last["net_rx_bps"].(float64) != 1 || last["disk_write_bps"].(float64) != 2 ||
		last["memory_limit_bytes"].(float64) != 512<<20 {
		t.Fatalf("last point = %v", last)
	}
	if _, ok := a["disk"]; ok {
		t.Fatal("disk before any measurement")
	}
	day := b.must(200, "GET", "/api/v1/accounts/"+acc.ID.String()+"/stats", nil)
	if day["range"] != "24h" || day["step_seconds"].(float64) != 300 || len(day["points"].([]any)) == 0 {
		t.Fatalf("24h = %v", day)
	}
	if c, _ := b.do("GET", "/api/v1/accounts/"+acc.ID.String()+"/stats?range=2y", nil); c != 422 {
		t.Fatalf("bad range: %d", c)
	}

	s := b.must(200, "GET", "/api/v1/sites/"+siteID+"/stats?range=1h", nil)
	if s["total_requests"].(float64) != 80 || s["total_bytes"].(float64) != 8000 || len(s["points"].([]any)) != 2 {
		t.Fatalf("site stats = %v", s)
	}

	// An app: its containers summed (a new container has no rate in its
	// first minute), the other account's claim ignored, and its domain's
	// requests in the same points.
	ap := b.must(200, "GET", "/api/v1/apps/"+appID+"/stats?range=1h", nil)
	apts := ap["points"].([]any)
	if len(apts) != 3 || ap["total_requests"].(float64) != 20 || ap["total_bytes"].(float64) != 200 {
		t.Fatalf("app stats = %v", ap)
	}
	alast := apts[2].(map[string]any)
	if alast["cpu_percent"].(float64) != 50 || alast["memory_bytes"].(float64) != 48<<20 || alast["memory_limit_bytes"].(float64) != 256<<20 ||
		alast["net_rx_bps"].(float64) != 1 || alast["requests"].(float64) != 10 {
		t.Fatalf("last app point = %v", alast)
	}

	// Host stats are the admin's.
	if c, _ := b.do("GET", "/api/v1/stats/host?range=1h", nil); c != 403 {
		t.Fatalf("user host stats: %d", c)
	}
	_, aEmail := e.createUser(authz.RoleAdmin)
	ab := e.browser()
	ab.login(aEmail)
	h := ab.must(200, "GET", "/api/v1/stats/host?range=1h", nil)
	var sawCPU bool
	for _, p := range h["points"].([]any) {
		if v, ok := p.(map[string]any)["cpu_percent"].(float64); ok && math.Abs(v-25) < 1e-9 {
			sawCPU = true
		}
	}
	if !sawCPU {
		t.Fatalf("host stats = %v", h)
	}

	// Someone else's account and site.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	for _, p := range []string{"/api/v1/accounts/" + acc.ID.String() + "/stats", "/api/v1/sites/" + siteID + "/stats", "/api/v1/apps/" + appID + "/stats"} {
		if c, _ := ob.do("GET", p, nil); c == 200 {
			t.Fatalf("other user read %s", p)
		}
	}

	// Disk: measured hourly, one warning a day at 90% of the limit.
	if _, err := e.pool.Exec(ctx, `UPDATE hosting_accounts SET limits = '{"disk_mb": 100}' WHERE id = $1`, acc.ID); err != nil {
		t.Fatal(err)
	}
	agent.diskB = 95 << 20
	for range 2 {
		if err := w.StatsHourly(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a = b.must(200, "GET", "/api/v1/accounts/"+acc.ID.String()+"/stats?range=1h", nil)
	d := a["disk"].(map[string]any)
	if d["used_bytes"].(float64) != 95<<20 || d["limit_bytes"].(float64) != 100<<20 || d["complete"] != true {
		t.Fatalf("disk = %v", d)
	}
	ns, err := e.q.ListNotifications(ctx, sqlc.ListNotificationsParams{UserID: owner.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	warned := 0
	for _, n := range ns {
		if n.Kind == "disk" && strings.Contains(n.Body, "95%") {
			warned++
		}
	}
	if warned != 1 {
		t.Fatalf("%d disk warnings", warned)
	}
}
