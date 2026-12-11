package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
)

// fakeDocker keeps containers and networks in maps.
type fakeDocker struct {
	image      string // image ID returned for any reference; "" = missing
	containers map[string]*fakeCtr
	networks   map[string]map[string]string
	calls      []string
	// execFn answers exec; nil fails every exec.
	execFn func(name string, spec execSpec) (execResult, error)
	execs  []execSpec
	// created records every spec passed to create.
	created []ctrSpec
	// ttyFn answers tty; nil fails every tty.
	ttyFn func(name string, spec ttySpec) (ttyConn, error)
}

type fakeCtr struct {
	spec  ctrSpec
	state string
}

func newFakeDocker() *fakeDocker {
	return &fakeDocker{image: "sha256:img1", containers: map[string]*fakeCtr{}, networks: map[string]map[string]string{}}
}

func (d *fakeDocker) execStream(_ context.Context, name string, spec execSpec, stdout, stderr io.Writer) (int, error) {
	d.execs = append(d.execs, spec)
	if d.execFn == nil {
		return 0, errors.New("exec not expected")
	}
	r, err := d.execFn(name, spec)
	if err != nil {
		return 0, err
	}
	_, _ = stdout.Write(r.Stdout)
	_, _ = stderr.Write(r.Stderr)
	return r.ExitCode, nil
}

func (d *fakeDocker) logTail(context.Context, string, int) ([]byte, error) {
	return []byte("listening\nboom: \x1b[31mcrash\x1b[0m\n"), nil
}

func (d *fakeDocker) logStream(_ context.Context, name string, tail int, follow bool, stdout, stderr io.Writer) error {
	d.calls = append(d.calls, fmt.Sprintf("logs %s %d %v", name, tail, follow))
	_, _ = io.WriteString(stdout, "2026-12-10T08:00:00.123456789Z listening on 8080\n2026-12-10T08:00:01Z GET / \x1b[32m200\x1b[0m\n")
	_, _ = io.WriteString(stderr, "2026-12-10T08:00:02Z warn: slow\nno time here\n")
	return nil
}

func (d *fakeDocker) listLabeled(_ context.Context, key, value string) ([]ctrInfo, error) {
	var out []ctrInfo
	for name, c := range d.containers {
		if c.spec.Labels[key] == value {
			out = append(out, ctrInfo{Name: name, State: c.state, Labels: c.spec.Labels})
		}
	}
	slices.SortFunc(out, func(a, b ctrInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (d *fakeDocker) imageID(context.Context, string) (string, error) {
	if d.image == "" {
		return "", errImageMissing
	}
	return d.image, nil
}

func (d *fakeDocker) inspect(_ context.Context, name string) (ctrState, error) {
	c, ok := d.containers[name]
	if !ok {
		return ctrState{}, nil
	}
	return ctrState{Exists: true, State: c.state, Labels: c.spec.Labels}, nil
}

func (d *fakeDocker) create(_ context.Context, s ctrSpec) error {
	d.calls = append(d.calls, "create "+s.Name)
	d.containers[s.Name] = &fakeCtr{spec: s, state: "created"}
	d.created = append(d.created, s)
	return nil
}

func (d *fakeDocker) start(_ context.Context, name string) error {
	d.calls = append(d.calls, "start "+name)
	d.containers[name].state = "running"
	return nil
}

func (d *fakeDocker) stop(_ context.Context, name string) error {
	d.calls = append(d.calls, "stop "+name)
	d.containers[name].state = "exited"
	return nil
}

func (d *fakeDocker) remove(_ context.Context, name string) (bool, error) {
	d.calls = append(d.calls, "remove "+name)
	_, ok := d.containers[name]
	delete(d.containers, name)
	return ok, nil
}

func (d *fakeDocker) ensureNetwork(_ context.Context, name string, labels map[string]string) error {
	d.networks[name] = labels
	return nil
}

func (d *fakeDocker) removeNetwork(_ context.Context, name string) (bool, error) {
	_, ok := d.networks[name]
	delete(d.networks, name)
	return ok, nil
}

func (d *fakeDocker) states(context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, c := range d.containers {
		out[c.spec.Labels[labelAccount]] = c.state
	}
	return out, nil
}

func (d *fakeDocker) exec(_ context.Context, name string, spec execSpec) (execResult, error) {
	d.execs = append(d.execs, spec)
	if d.execFn == nil {
		return execResult{}, errors.New("no exec in this test")
	}
	return d.execFn(name, spec)
}

func (d *fakeDocker) usage(context.Context) ([]ctrUsage, error) {
	d.calls = append(d.calls, "usage")
	var out []ctrUsage
	for name, c := range d.containers {
		if c.state != "running" {
			continue
		}
		u := ctrUsage{Account: strings.TrimPrefix(name, containerName("")), Read: time.Unix(100, 0), CPUNanos: 2_500_000_000, MemoryBytes: 1 << 20, RxBytes: 10, TxBytes: 20}
		if c.spec.Labels[labelKind] == "app" {
			u.Account, u.App, u.Container = c.spec.Labels[labelAccount], c.spec.Labels[labelApp], name
		}
		out = append(out, u)
	}
	return out, nil
}

func (d *fakeDocker) tty(_ context.Context, name string, spec ttySpec) (ttyConn, error) {
	d.calls = append(d.calls, "tty "+name)
	if d.ttyFn == nil {
		return nil, errors.New("no tty in this test")
	}
	return d.ttyFn(name, spec)
}

const (
	siteA = "0193a5f0-0000-7000-8000-00000000000a"
	siteB = "0193a5f0-0000-7000-8000-00000000000b"
)

// newRuntimeService returns a service with account "shop" (uid 20010)
// already on the fake host.
func newRuntimeService(t *testing.T) (*Service, *fakeHost, *fakeDocker) {
	t.Helper()
	s, h := newTestService(t)
	pw := filepath.Join(s.EtcRoot, "passwd")
	b, _ := os.ReadFile(pw)
	b = append(b, "h_shop:x:20010:20011::/srv/acc/shop:/usr/sbin/nologin\n"...)
	if err := os.WriteFile(pw, b, 0o600); err != nil {
		t.Fatal(err)
	}
	d := newFakeDocker()
	s.docker = d
	s.Runtime = RuntimeConfig{Root: "/srv/rt", Image: "orbiopanel/ols:test", PHPVersions: []string{"8.3", "8.4"}}
	return s, h, d
}

func ensureReq(vhosts ...*agentv1.Vhost) *agentv1.EnsureAccountRuntimeRequest {
	return &agentv1.EnsureAccountRuntimeRequest{Meta: meta(), Account: ref("shop", 20010), HostPort: 30010, Vhosts: vhosts}
}

func TestEnsureAccountRuntimeCreatesHardenedContainer(t *testing.T) {
	s, h, d := newRuntimeService(t)
	r, err := s.EnsureAccountRuntime(context.Background(), ensureReq(
		&agentv1.Vhost{Id: siteA, Domains: []string{"shop.example.com", "www.shop.example.com"}, DocRoot: "sites/shop/public", PhpVersion: "8.4"},
	))
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetRecreated() || r.GetState() != "running" {
		t.Fatalf("response = %v", r)
	}
	c := d.containers["orbio-shop"]
	if c == nil {
		t.Fatal("container not created")
	}
	sp := c.spec
	if sp.User != "20010:20011" {
		t.Errorf("user = %q, want the account uid:gid", sp.User)
	}
	if !sp.ReadOnly || !slices.Equal(sp.CapDrop, []string{"ALL"}) || !slices.Contains(sp.SecurityOpt, "no-new-privileges") {
		t.Errorf("container is not hardened: %+v", sp)
	}
	if sp.HostPort != 30010 || sp.Network != "orbio-net-shop" || sp.ImageID != "sha256:img1" {
		t.Errorf("spec = %+v", sp)
	}
	if sp.MemoryBytes != 1024<<20 || sp.NanoCPUs != 1_000_000_000 || sp.Pids != 512 {
		t.Errorf("default limits not applied: %+v", sp)
	}
	wantBinds := []bindMount{
		{Source: "/srv/acc/shop", Target: "/home/site"},
		{Source: "/srv/rt/shop/ols", Target: "/etc/orbio/ols", ReadOnly: true},
		{Source: "/srv/rt/shop/cron", Target: "/etc/orbio/cron", ReadOnly: true},
		{Source: "/srv/rt/shop/passwd", Target: "/etc/passwd", ReadOnly: true},
		{Source: "/srv/rt/shop/group", Target: "/etc/group", ReadOnly: true},
	}
	if !slices.Equal(sp.Binds, wantBinds) {
		t.Errorf("binds = %+v", sp.Binds)
	}
	if _, ok := d.networks["orbio-net-shop"]; !ok {
		t.Error("network not created")
	}

	files := h.runtime["shop"]
	conf := string(files["ols/httpd_config.conf"])
	for _, want := range []string{
		"map                     s0193a5f000007000800000000000000a shop.example.com, www.shop.example.com",
		"extprocessor lsphp84 {", "uds://tmp/lsphp/84.sock", "autoStart               0",
	} {
		if !strings.Contains(conf, want) {
			t.Errorf("httpd_config.conf lacks %q:\n%s", want, conf)
		}
	}
	if strings.Contains(conf, "lsphp83") {
		t.Error("an unused PHP version is configured")
	}
	vh := string(files["ols/vhosts/s0193a5f000007000800000000000000a.conf"])
	if !strings.Contains(vh, "docRoot                   /home/site/sites/shop/public") || !strings.Contains(vh, "lsapi:lsphp84 php") {
		t.Errorf("vhost config:\n%s", vh)
	}
	if got := string(files["ols/php-workers"]); got != "84 16\n" {
		t.Errorf("php-workers = %q", got)
	}
	if !strings.Contains(string(files["passwd"]), "site:x:20010:20011:") {
		t.Errorf("passwd = %s", files["passwd"])
	}
}

func TestEnsureAccountRuntimeIsIdempotentAndRecreatesOnChange(t *testing.T) {
	s, _, d := newRuntimeService(t)
	ctx := context.Background()
	v := &agentv1.Vhost{Id: siteA, Domains: []string{"a.example.com"}, DocRoot: "sites/a/public", PhpVersion: "8.4"}
	if _, err := s.EnsureAccountRuntime(ctx, ensureReq(v)); err != nil {
		t.Fatal(err)
	}
	d.calls = nil
	r, err := s.EnsureAccountRuntime(ctx, ensureReq(v))
	if err != nil {
		t.Fatal(err)
	}
	if r.GetRecreated() || len(d.calls) != 0 {
		t.Fatalf("second identical call changed things: %v", d.calls)
	}

	// A stopped container is started again without being recreated.
	d.containers["orbio-shop"].state = "exited"
	if _, err := s.EnsureAccountRuntime(ctx, ensureReq(v)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.calls, []string{"start orbio-shop"}) {
		t.Fatalf("calls = %v", d.calls)
	}

	// New site: config changes, so the container is recreated.
	d.calls = nil
	w := &agentv1.Vhost{Id: siteB, Domains: []string{"b.example.com"}, DocRoot: "sites/b/public"}
	r, err = s.EnsureAccountRuntime(ctx, ensureReq(v, w))
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetRecreated() || !slices.Equal(d.calls, []string{"remove orbio-shop", "create orbio-shop", "start orbio-shop"}) {
		t.Fatalf("recreated=%v calls=%v", r.GetRecreated(), d.calls)
	}

	// A rebuilt image (new ID) also recreates.
	d.calls = nil
	d.image = "sha256:img2"
	if r, _ = s.EnsureAccountRuntime(ctx, ensureReq(v, w)); !r.GetRecreated() {
		t.Fatal("new image did not recreate the container")
	}
}

func TestEnsureAccountRuntimeSuspendedStops(t *testing.T) {
	s, _, _ := newRuntimeService(t)
	ctx := context.Background()
	if _, err := s.EnsureAccountRuntime(ctx, ensureReq()); err != nil {
		t.Fatal(err)
	}
	req := ensureReq()
	req.Suspended = true
	r, err := s.EnsureAccountRuntime(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if r.GetState() != "exited" || r.GetRecreated() {
		t.Fatalf("response = %v", r)
	}
}

func TestStaticVhostRefusesPHPSource(t *testing.T) {
	s, h, _ := newRuntimeService(t)
	if _, err := s.EnsureAccountRuntime(context.Background(), ensureReq(
		&agentv1.Vhost{Id: siteA, Domains: []string{"static.example.com"}, DocRoot: "sites/static"},
	)); err != nil {
		t.Fatal(err)
	}
	vh := string(h.runtime["shop"]["ols/vhosts/s0193a5f000007000800000000000000a.conf"])
	if strings.Contains(vh, "scripthandler") || !strings.Contains(vh, "allowBrowse             0") {
		t.Fatalf("static vhost:\n%s", vh)
	}
	if got := string(h.runtime["shop"]["ols/php-workers"]); got != "" {
		t.Fatalf("php-workers = %q, want none", got)
	}
}

func TestEnsureAccountRuntimeCreatesDocRoots(t *testing.T) {
	s, h, _ := newRuntimeService(t)
	if _, err := s.EnsureAccountRuntime(context.Background(), ensureReq(
		&agentv1.Vhost{Id: siteA, Domains: []string{"a.example.com"}, DocRoot: "sites/a/public", PhpVersion: "8.4"},
		&agentv1.Vhost{Id: siteB, Domains: []string{"b.example.com"}, DocRoot: "sites/a/public"},
	)); err != nil {
		t.Fatal(err)
	}
	if got := h.docRoots["shop"]; !slices.Equal(got, []string{"sites/a/public"}) {
		t.Fatalf("doc roots = %v, want one shared root", got)
	}
	// No sites: nothing to create.
	h.docRoots = nil
	if _, err := s.EnsureAccountRuntime(context.Background(), ensureReq()); err != nil {
		t.Fatal(err)
	}
	if h.docRoots != nil {
		t.Fatalf("doc roots created for an account without sites: %v", h.docRoots)
	}
}

func TestEnsureAccountRuntimeRefuses(t *testing.T) {
	good := func() *agentv1.Vhost {
		return &agentv1.Vhost{Id: siteA, Domains: []string{"a.example.com"}, DocRoot: "sites/a", PhpVersion: "8.4"}
	}
	cases := map[string]struct {
		edit func(*Service, *fakeHost, *fakeDocker, *agentv1.EnsureAccountRuntimeRequest)
		code codes.Code
		msg  string
	}{
		"not configured": {func(s *Service, _ *fakeHost, _ *fakeDocker, _ *agentv1.EnsureAccountRuntimeRequest) { s.docker = nil },
			codes.FailedPrecondition, "runtime_unavailable"},
		"not root": {func(_ *Service, h *fakeHost, _ *fakeDocker, _ *agentv1.EnsureAccountRuntimeRequest) { h.root = false },
			codes.FailedPrecondition, "agent_not_root"},
		"image missing": {func(_ *Service, _ *fakeHost, d *fakeDocker, _ *agentv1.EnsureAccountRuntimeRequest) { d.image = "" },
			codes.FailedPrecondition, "runtime_image_missing"},
		"no linux user": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Account = ref("other", 20010)
		}, codes.NotFound, "account_missing"},
		"uid mismatch": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Account = ref("shop", 20099)
		}, codes.FailedPrecondition, "account_conflict"},
		"privileged port": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) { r.HostPort = 80 },
			codes.InvalidArgument, "invalid_runtime_request"},
		"config injection in domain": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Vhosts[0].Domains = []string{"a.example.com\n}\nlistener evil {"}
		}, codes.InvalidArgument, "invalid_runtime_request"},
		"wildcard domain": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Vhosts[0].Domains = []string{"*.example.com"}
		}, codes.InvalidArgument, "invalid_runtime_request"},
		"domain on two sites": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Vhosts = append(r.Vhosts, &agentv1.Vhost{Id: siteB, Domains: []string{"a.example.com"}, DocRoot: "sites/b"})
		}, codes.InvalidArgument, "invalid_runtime_request"},
		"doc root escape": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Vhosts[0].DocRoot = "sites/../../etc"
		}, codes.InvalidArgument, "invalid_runtime_request"},
		"unsupported php": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Vhosts[0].PhpVersion = "7.4"
		}, codes.InvalidArgument, "invalid_runtime_request"},
		"bad site id": {func(_ *Service, _ *fakeHost, _ *fakeDocker, r *agentv1.EnsureAccountRuntimeRequest) {
			r.Vhosts[0].Id = "../x"
		}, codes.InvalidArgument, "invalid_runtime_request"},
		"doc root blocked by a symlink": {func(_ *Service, h *fakeHost, _ *fakeDocker, _ *agentv1.EnsureAccountRuntimeRequest) {
			h.docRootErr = errDocRootBlocked
		}, codes.FailedPrecondition, "doc_root_blocked"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, h, d := newRuntimeService(t)
			req := ensureReq(good())
			tc.edit(s, h, d, req)
			_, err := s.EnsureAccountRuntime(context.Background(), req)
			wantCode(t, err, tc.code, tc.msg)
			if len(d.containers) != 0 {
				t.Fatal("a refused request created a container")
			}
		})
	}
}

func TestRemoveAccountRuntime(t *testing.T) {
	s, h, d := newRuntimeService(t)
	ctx := context.Background()
	if _, err := s.EnsureAccountRuntime(ctx, ensureReq()); err != nil {
		t.Fatal(err)
	}
	req := &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: ref("shop", 20010)}
	r, err := s.RemoveAccountRuntime(ctx, req)
	if err != nil || !r.GetRemoved() {
		t.Fatalf("remove = %v, %v", r, err)
	}
	if len(d.containers) != 0 || len(d.networks) != 0 || len(h.runtime) != 0 {
		t.Fatal("something was left behind")
	}
	if r, err = s.RemoveAccountRuntime(ctx, req); err != nil || r.GetRemoved() {
		t.Fatalf("second remove = %v, %v", r, err)
	}
}

func TestListAccountsReportsContainerState(t *testing.T) {
	s, _, _ := newRuntimeService(t)
	if _, err := s.EnsureAccountRuntime(context.Background(), ensureReq()); err != nil {
		t.Fatal(err)
	}
	r, err := s.ListAccounts(context.Background(), &agentv1.ListAccountsRequest{Meta: meta()})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range r.GetAccounts() {
		if a.GetName() == "shop" {
			if a.GetContainerState() != "running" {
				t.Fatalf("state = %q", a.GetContainerState())
			}
			return
		}
	}
	t.Fatal("shop not listed")
}

func TestLimitsAreClamped(t *testing.T) {
	got := resolveLimits(&agentv1.RuntimeLimits{MemoryMb: 1, CpuMillis: 1 << 30, Pids: 0})
	if got != (limits{MemoryMB: 128, CPUMillis: 64000, Pids: 512}) {
		t.Fatalf("limits = %+v", got)
	}
}

func TestValidHostname(t *testing.T) {
	for _, h := range []string{"example.com", "a.b.example.co.uk", "xn--bcher-kva.example", "a-b.example.com", "1.example.com"} {
		if !ValidHostname(h) {
			t.Errorf("%q refused", h)
		}
	}
	for _, h := range []string{"", "localhost", "Example.com", "-a.example.com", "a-.example.com", "*.example.com",
		"a..example.com", ".example.com", "example.com.", "a b.example.com", "a.example.com\n", "10.0.0.1",
		strings.Repeat("a", 64) + ".com", "a.example,com"} {
		if ValidHostname(h) {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestValidDocRoot(t *testing.T) {
	for _, p := range []string{"public", "sites/example.com/public", "a/b_c/d-e/.well"} {
		if !ValidDocRoot(p) {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range []string{"", "/srv", "..", "a/../b", "a/./b", "a//b", "a/", "a b", "a\nb", "a/$VH_ROOT",
		strings.Repeat("a/", 17) + "a"} {
		if ValidDocRoot(p) {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestParsePHPVersions(t *testing.T) {
	got, err := ParsePHPVersions(" 8.3,8.4,,8.4 ")
	if err != nil || !slices.Equal(got, []string{"8.3", "8.4"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := ParsePHPVersions("8.4;rm"); err == nil {
		t.Fatal("bad version accepted")
	}
}

// FuzzRuntimeInputs checks that nothing the validators accept can carry
// characters that would change the meaning of an OpenLiteSpeed config line.
func FuzzRuntimeInputs(f *testing.F) {
	for _, s := range []string{"example.com", "sites/a/public", "a\n}", "../x", "a b", "$VH_ROOT"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		bad := func(r rune) bool {
			return r <= ' ' || r == '}' || r == '{' || r == '$' || r == ',' || r == '"' || r > '~'
		}
		if ValidHostname(s) && strings.ContainsFunc(s, bad) {
			t.Fatalf("hostname %q accepted", s)
		}
		if ValidDocRoot(s) {
			if strings.ContainsFunc(s, bad) || strings.HasPrefix(s, "/") || slices.Contains(strings.Split(s, "/"), "..") {
				t.Fatalf("doc root %q accepted", s)
			}
		}
	})
}

func TestDockerErrorsClassified(t *testing.T) {
	pool := errors.New("Error response from daemon: all predefined address pools have been fully subnetted: could not find an available, non-overlapping IPv4 address pool among the defaults to assign to the network")
	if !isPoolExhausted(pool) || isPoolExhausted(errors.New("network not found")) {
		t.Fatal("isPoolExhausted")
	}
	if !isPortConflict(errors.New("Bind for 127.0.0.1:30010 failed: port is already allocated")) || isPortConflict(pool) {
		t.Fatal("isPortConflict")
	}
}
