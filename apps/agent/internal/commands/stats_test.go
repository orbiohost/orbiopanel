package commands

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

const testProcStat = `cpu  1000 200 300 5000 400 50 60 70 0 0
cpu0 500 100 150 2500 200 25 30 35 0 0
intr 12345
`

const testNetDev = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 9999 10 0 0 0 0 0 0 9999 10 0 0 0 0 0 0
  eth0: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0
docker0: 500 5 0 0 0 0 0 0 500 5 0 0 0 0 0 0
vethab12: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0
br-1234: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0
  ens5: 30 1 0 0 0 0 0 0 40 1 0 0 0 0 0 0
`

func TestParseProcStatCPU(t *testing.T) {
	got, err := ParseProcStatCPU([]byte(testProcStat))
	if err != nil {
		t.Fatal(err)
	}
	// user+nice+system+irq+softirq+steal = 1680 ticks = 16.8 s.
	if got != 16.8 {
		t.Fatalf("busy = %v", got)
	}
	for _, bad := range []string{"", "cpu 1 2 3\n", "cpu a b c d e f g h\n", "cpu0 1 2 3 4 5 6 7 8\n"} {
		if _, err := ParseProcStatCPU([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestParseNetDev(t *testing.T) {
	rx, tx, err := ParseNetDev([]byte(testNetDev))
	if err != nil {
		t.Fatal(err)
	}
	if rx != 1030 || tx != 2040 {
		t.Fatalf("rx %d tx %d", rx, tx)
	}
	if _, _, err := ParseNetDev([]byte("header only\n")); err == nil {
		t.Error("accepted no interfaces")
	}
	if _, _, err := ParseNetDev([]byte("eth0: 1 2 3\n")); err == nil {
		t.Error("accepted short line")
	}
}

const testCaddyMetrics = `# HELP caddy_http_requests_total Counter of HTTP(S) requests made.
# TYPE caddy_http_requests_total counter
caddy_http_requests_total{handler="reverse_proxy",host="Shop.example",server="edge_https"} 7
caddy_http_requests_total{handler="reverse_proxy",host="shop.example",server="edge_http"} 3
caddy_http_requests_total{handler="static_response",host="shop.example",server="edge_http"} 100
caddy_http_requests_total{handler="reverse_proxy",host="_other",server="edge_https"} 5
caddy_http_requests_total{handler="reverse_proxy",host="we\"ird\\x",server="edge_https"} 1
caddy_http_response_size_bytes_sum{code="200",handler="reverse_proxy",host="shop.example",method="GET",server="edge_https"} 1.5e+06
caddy_http_response_size_bytes_sum{code="404",handler="reverse_proxy",host="shop.example",method="GET",server="edge_https"} 500
caddy_http_response_size_bytes_count{code="200",handler="reverse_proxy",host="shop.example",method="GET",server="edge_https"} 9
caddy_http_response_size_bytes_bucket{code="200",handler="reverse_proxy",host="shop.example",le="+Inf",method="GET",server="edge_https"} 9
`

func TestParseCaddyTraffic(t *testing.T) {
	m, err := ParseCaddyTraffic([]byte(testCaddyMetrics))
	if err != nil {
		t.Fatal(err)
	}
	if got := m["shop.example"]; got != (HostCount{Requests: 10, Bytes: 1_500_500}) {
		t.Fatalf("shop = %+v", got)
	}
	if got := m[`we"ird\x`]; got.Requests != 1 {
		t.Fatalf("escaped host = %+v (%v)", got, m)
	}
	if _, ok := m["_other"]; ok {
		t.Error("_other counted")
	}
	for _, bad := range []string{
		`caddy_http_requests_total{handler="reverse_proxy",host="a} 1`,
		`caddy_http_requests_total{handler=reverse_proxy} 1`,
		`caddy_http_requests_total{handler="reverse_proxy",host="a"}`,
		`caddy_http_requests_total{handler="reverse_proxy",host="a"} -1`,
		`caddy_http_requests_total{handler="reverse_proxy",host="a"} NaN`,
	} {
		if _, err := ParseCaddyTraffic([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func FuzzParseCaddyTraffic(f *testing.F) {
	f.Add([]byte(testCaddyMetrics))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := ParseCaddyTraffic(b)
		if err == nil && len(m) > maxTrafficHosts {
			t.Fatal("too many hosts")
		}
	})
}

func TestHostMetrics(t *testing.T) {
	proc := t.TempDir()
	write := func(name, s string) {
		t.Helper()
		p := filepath.Join(proc, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("stat", testProcStat)
	write("meminfo", "MemTotal: 2048 kB\nMemAvailable: 1024 kB\n")
	write("loadavg", "0.50 0.40 0.30 1/100 42\n")
	s := &Service{ProcRoot: proc, Accounts: AccountConfig{Root: t.TempDir()}}
	_, err := s.HostMetrics(context.Background(), &agentv1.HostMetricsRequest{Meta: meta()})
	if status.Code(err) != codes.Internal {
		t.Fatalf("missing net/dev: %v", err)
	}
	write("net/dev", testNetDev)
	r, err := s.HostMetrics(context.Background(), &agentv1.HostMetricsRequest{Meta: meta()})
	if err != nil {
		t.Fatal(err)
	}
	if r.GetCpuBusySeconds() != 16.8 || r.GetMemoryTotalBytes() != 2048<<10 || r.GetLoad1() != 0.5 ||
		r.GetNetRxBytes() != 1030 || r.GetCpuCount() == 0 || r.GetReadUnixNano() == 0 {
		t.Fatalf("got %v", r)
	}
	if r.GetDiskTotalBytes() == 0 || r.GetDiskUsedBytes() > r.GetDiskTotalBytes() {
		t.Fatalf("disk %d/%d", r.GetDiskUsedBytes(), r.GetDiskTotalBytes())
	}
}

func TestAccountMetrics(t *testing.T) {
	s, _, d := newRuntimeService(t)
	s.docker = nil
	if _, err := s.AccountMetrics(context.Background(), &agentv1.AccountMetricsRequest{Meta: meta()}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("no runtime: %v", err)
	}
	s.docker = d
	d.containers[containerName("shop")] = &fakeCtr{state: "running"}
	d.containers[containerName("idle")] = &fakeCtr{state: "exited"}
	r, err := s.AccountMetrics(context.Background(), &agentv1.AccountMetricsRequest{Meta: meta()})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetAccounts()) != 1 {
		t.Fatalf("got %v", r)
	}
	a := r.GetAccounts()[0]
	if a.GetAccount() != "shop" || a.GetCpuSeconds() != 2.5 || a.GetMemoryBytes() != 1<<20 || a.GetNetTxBytes() != 20 {
		t.Fatalf("got %v", a)
	}
}

func TestDiskUsage(t *testing.T) {
	s, home := newFilesService(t)
	if err := os.MkdirAll(filepath.Join(home, "public_html", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 100<<10)
	if err := os.WriteFile(filepath.Join(home, "public_html", "deep", "a.bin"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	// A hard link counts once; a symlink to outside the home is not followed.
	if err := os.Link(filepath.Join(home, "public_html", "deep", "a.bin"), filepath.Join(home, "b.bin")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "huge"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}
	r, err := s.DiskUsage(context.Background(), &agentv1.DiskUsageRequest{Meta: meta(), Account: site()})
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetComplete() || r.GetUsedBytes() < 100<<10 || r.GetUsedBytes() > 400<<10 {
		t.Fatalf("got %v", r)
	}
	if _, err := s.DiskUsage(context.Background(), &agentv1.DiskUsageRequest{Meta: meta(), Account: ref("site", 1)}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad ref: %v", err)
	}
}

func TestEdgeTraffic(t *testing.T) {
	s, _, c := newEdgeService(t)
	c.metricsText = testCaddyMetrics
	r, err := s.EdgeTraffic(context.Background(), &agentv1.EdgeTrafficRequest{Meta: meta()})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range r.GetHosts() {
		if h.GetHost() == "shop.example" && h.GetRequests() == 10 {
			found = true
		}
	}
	if !found {
		t.Fatalf("got %v", r)
	}
	s.caddy = nil
	if _, err := s.EdgeTraffic(context.Background(), &agentv1.EdgeTrafficRequest{Meta: meta()}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("no edge: %v", err)
	}
}
