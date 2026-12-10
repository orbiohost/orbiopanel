package commands

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
)

const (
	appID = "0193a5f0-0000-7000-8000-0000000000a1"
	relA  = "0193a5f0-0000-7000-8000-0000000000b1"
	relB  = "0193a5f0-0000-7000-8000-0000000000b2"
	sha40 = "0123456789abcdef0123456789abcdef01234567"
)

type fakeBuildStream struct {
	grpc.ServerStream
	ctx  context.Context
	msgs []*agentv1.BuildReleaseResponse
}

func (f *fakeBuildStream) Context() context.Context { return f.ctx }
func (f *fakeBuildStream) Send(m *agentv1.BuildReleaseResponse) error {
	f.msgs = append(f.msgs, m)
	return nil
}

func (f *fakeBuildStream) lines() []string {
	var out []string
	for _, m := range f.msgs {
		if l := m.GetLine(); l != nil {
			out = append(out, l.GetText())
		}
	}
	return out
}

func newAppsService(t *testing.T) (*Service, *fakeDocker) {
	t.Helper()
	s, _, d := newRuntimeService(t)
	s.Runtime.NodeImage = "orbiopanel/node:test"
	s.Runtime.NodeVersions = []string{"22", "24"}
	return s, d
}

func appRef() *agentv1.AppRef {
	return &agentv1.AppRef{Account: ref("shop", 20010), Id: appID, Name: "shop-api"}
}

func buildReq() *agentv1.BuildReleaseRequest {
	return &agentv1.BuildReleaseRequest{
		Meta: meta(), App: appRef(), ReleaseId: relA, Runtime: "node", RuntimeVersion: "24",
		GitUrl: "https://github.com/acme/shop-api.git", GitBranch: "main",
		BuildCmd: "npm ci && npm run build", ReleaseCmd: "npm run migrate",
	}
}

// okExec answers every step of a build as a healthy one would.
func okExec(_ string, spec execSpec) (execResult, error) {
	if slices.Contains(spec.Cmd, "log") {
		return execResult{Stdout: []byte(sha40 + "\nAdd checkout \x1b[31mpage\n")}, nil
	}
	if spec.Cmd[0] == appEntry {
		return execResult{Stdout: []byte("added 12 packages\r\nbuilt\n"), Stderr: []byte("npm warn deprecated\n")}, nil
	}
	return execResult{}, nil
}

func TestBuildReleaseRunsStepsInHardenedContainer(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	st := &fakeBuildStream{ctx: context.Background()}
	if err := s.BuildRelease(buildReq(), st); err != nil {
		t.Fatal(err)
	}
	last := st.msgs[len(st.msgs)-1].GetResult()
	if last.GetCommitSha() != sha40 || last.GetCommitMessage() != "Add checkout page" {
		t.Fatalf("result = %v", last)
	}
	// The build container is created, started and always removed.
	name := buildContainer(relA)
	if !slices.Contains(d.calls, "create "+name) || d.calls[len(d.calls)-1] != "remove "+name {
		t.Fatalf("calls = %v", d.calls)
	}
	if _, ok := d.containers[name]; ok {
		t.Fatal("build container left behind")
	}
	var spec ctrSpec
	for _, e := range d.execs {
		if e.User != "20010:20011" {
			t.Errorf("exec %v as %q, want the account", e.Cmd, e.User)
		}
	}
	// Re-create to look at the spec (the fake deleted it).
	_ = spec
	var clone []string
	for _, e := range d.execs {
		if slices.Contains(e.Cmd, "clone") {
			clone = e.Cmd
		}
	}
	// URL and branch are separate argv entries after "--" and the
	// protocol is restricted on the command line.
	i := slices.Index(clone, "--")
	if i < 0 || clone[i+1] != "https://github.com/acme/shop-api.git" || !slices.Contains(clone, "protocol.allow=never") ||
		!slices.Contains(clone, "protocol.https.allow=always") || clone[slices.Index(clone, "--branch")+1] != "main" {
		t.Fatalf("clone argv = %q", clone)
	}
	var build, release *execSpec
	for i, e := range d.execs {
		if e.Cmd[0] == appEntry {
			if slices.Contains(e.Env, "ORBIO_CMD=npm ci && npm run build") {
				build = &d.execs[i]
			}
			if slices.Contains(e.Env, "ORBIO_CMD=npm run migrate") {
				release = &d.execs[i]
			}
		}
	}
	if build == nil || release == nil || build.WorkDir != "/home/site/apps/shop-api/releases/"+relA ||
		!slices.Contains(build.Env, "ORBIO_NODE_VERSION=24") || !slices.Contains(release.Env, "NODE_ENV=production") {
		t.Fatalf("build = %+v, release = %+v", build, release)
	}
	got := strings.Join(st.lines(), "|")
	for _, want := range []string{"added 12 packages", "built", "npm warn deprecated", "Commit " + sha40[:12] + " Add checkout page"} {
		if !strings.Contains(got, want) {
			t.Errorf("lines %q lack %q", got, want)
		}
	}
	if strings.ContainsAny(got, "\r\x1b") {
		t.Errorf("control characters in %q", got)
	}
}

func TestBuildReleaseSpec(t *testing.T) {
	s, d := newAppsService(t)
	var spec ctrSpec
	d.execFn = func(name string, e execSpec) (execResult, error) {
		spec = d.containers[name].spec
		return okExec(name, e)
	}
	if err := s.BuildRelease(buildReq(), &fakeBuildStream{ctx: context.Background()}); err != nil {
		t.Fatal(err)
	}
	if spec.User != "20010:20011" || !spec.ReadOnly || !slices.Equal(spec.CapDrop, []string{"ALL"}) ||
		!slices.Contains(spec.SecurityOpt, "no-new-privileges") || spec.HostPort != 0 || !spec.NoRestart ||
		spec.MemoryBytes != buildMemoryBytes || spec.Network != "orbio-net-shop" || spec.Labels[labelKind] != "build" {
		t.Fatalf("spec = %+v", spec)
	}
	if !slices.ContainsFunc(spec.Binds, func(b bindMount) bool { return b.Source == "/srv/acc/shop" && b.Target == ctrHome && !b.ReadOnly }) {
		t.Fatalf("binds = %+v", spec.Binds)
	}
}

func TestBuildReleaseFailures(t *testing.T) {
	cases := []struct {
		name string
		fail func(execSpec) bool
		want string
	}{
		{"clone", func(e execSpec) bool { return slices.Contains(e.Cmd, "clone") }, "clone_failed"},
		{"build", func(e execSpec) bool { return slices.Contains(e.Env, "ORBIO_CMD=npm ci && npm run build") }, "build_failed"},
		{"release", func(e execSpec) bool { return slices.Contains(e.Env, "ORBIO_CMD=npm run migrate") }, "release_command_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, d := newAppsService(t)
			d.execFn = func(name string, e execSpec) (execResult, error) {
				if c.fail(e) {
					return execResult{ExitCode: 1, Stderr: []byte("nope\n")}, nil
				}
				return okExec(name, e)
			}
			st := &fakeBuildStream{ctx: context.Background()}
			wantMsg(t, s.BuildRelease(buildReq(), st), c.want)
			// The half-built release is removed inside the container.
			lastExec := d.execs[len(d.execs)-1]
			if !slices.Equal(lastExec.Cmd, []string{"rm", "-rf", "--", "/home/site/apps/shop-api/releases/" + relA}) {
				t.Fatalf("last exec = %v", lastExec.Cmd)
			}
			if len(d.containers) != 0 {
				t.Fatal("container left behind")
			}
		})
	}
}

func TestBuildReleaseRefusesBadInput(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	bad := []func(r *agentv1.BuildReleaseRequest){
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "file:///etc" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "ext::sh -c touch% /tmp/x" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "https://user:pw@github.com/a/b" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "https://127.0.0.1/a/b" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "https://10.0.0.1/a/b" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "https://localhost/a/b" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "https://github.com/a/b#x" },
		func(r *agentv1.BuildReleaseRequest) { r.GitBranch = "--upload-pack=touch" },
		func(r *agentv1.BuildReleaseRequest) { r.GitBranch = "a..b" },
		func(r *agentv1.BuildReleaseRequest) { r.Commit = "HEAD" },
		func(r *agentv1.BuildReleaseRequest) { r.BuildCmd = "npm ci\nrm -rf /" },
		func(r *agentv1.BuildReleaseRequest) { r.RuntimeVersion = "18" },
		func(r *agentv1.BuildReleaseRequest) { r.Runtime = "python" },
		func(r *agentv1.BuildReleaseRequest) { r.App.Name = "../x" },
		func(r *agentv1.BuildReleaseRequest) { r.ReleaseId = "../../etc" },
	}
	for i, mut := range bad {
		r := buildReq()
		mut(r)
		err := s.BuildRelease(r, &fakeBuildStream{ctx: context.Background()})
		if err == nil || !strings.Contains(err.Error(), "invalid_") {
			t.Errorf("case %d: err = %v", i, err)
		}
	}
	if len(d.calls) != 0 {
		t.Fatalf("docker used: %v", d.calls)
	}
}

func TestBuildReleaseOneAtATime(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	buildLocks.Store("shop", true)
	defer buildLocks.Delete("shop")
	wantMsg(t, s.BuildRelease(buildReq(), &fakeBuildStream{ctx: context.Background()}), "build_busy")
}

func TestBuildReleaseOff(t *testing.T) {
	s, _ := newAppsService(t)
	s.Runtime.NodeImage = ""
	wantMsg(t, s.BuildRelease(buildReq(), &fakeBuildStream{ctx: context.Background()}), "apps_unavailable")
}

func TestBuildReleaseCommitCheckout(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	r := buildReq()
	r.Commit = sha40
	if err := s.BuildRelease(r, &fakeBuildStream{ctx: context.Background()}); err != nil {
		t.Fatal(err)
	}
	var co []string
	for _, e := range d.execs {
		if slices.Contains(e.Cmd, "checkout") {
			co = e.Cmd
		}
	}
	if len(co) == 0 || co[len(co)-2] != sha40 || co[len(co)-1] != "--" {
		t.Fatalf("checkout argv = %q", co)
	}
}

func startReq(rid string, port uint32) *agentv1.StartAppReleaseRequest {
	return &agentv1.StartAppReleaseRequest{
		Meta: meta(), App: appRef(), ReleaseId: rid, Runtime: "node", RuntimeVersion: "24",
		StartCmd: "npm start", HealthPath: "/healthz", HostPort: port,
	}
}

func stubHealth(t *testing.T, fn func(u string) (int, error)) {
	t.Helper()
	old, oldEvery := healthGet, healthEvery
	healthGet = func(_ context.Context, u string) (int, error) { return fn(u) }
	healthEvery = time.Millisecond
	t.Cleanup(func() { healthGet, healthEvery = old, oldEvery })
}

func TestStartAppReleaseHealthy(t *testing.T) {
	s, d := newAppsService(t)
	var asked string
	stubHealth(t, func(u string) (int, error) { asked = u; return 302, nil })
	r, err := s.StartAppRelease(context.Background(), startReq(relA, 40001))
	if err != nil || !r.GetHealthy() {
		t.Fatalf("r = %v, err = %v", r, err)
	}
	if asked != "http://127.0.0.1:40001/healthz" {
		t.Fatalf("health URL = %q", asked)
	}
	c := d.containers[appContainer(relA)]
	if c == nil || c.state != "running" {
		t.Fatal("app container not running")
	}
	sp := c.spec
	if sp.HostPort != 40001 || sp.NoRestart || !sp.ReadOnly || sp.WorkDir != "/home/site/apps/shop-api/releases/"+relA ||
		!slices.Contains(sp.Env, "PORT=8080") || !slices.Contains(sp.Env, "ORBIO_CMD=npm start") ||
		sp.Labels[labelApp] != appID || sp.Labels[labelKind] != "app" || sp.User != "20010:20011" {
		t.Fatalf("spec = %+v", sp)
	}
}

func TestStartAppReleaseUnhealthy(t *testing.T) {
	s, d := newAppsService(t)
	stubHealth(t, func(string) (int, error) { return 500, nil })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	r, err := s.StartAppRelease(ctx, startReq(relA, 40001))
	if err != nil || r.GetHealthy() || r.GetReason() != "status 500" {
		t.Fatalf("r = %v, err = %v", r, err)
	}
	if !slices.Equal(r.GetLogTail(), []string{"listening", "boom: crash"}) {
		t.Fatalf("tail = %q", r.GetLogTail())
	}
	if len(d.containers) != 0 {
		t.Fatal("unhealthy container kept")
	}
}

func TestStartAppReleaseExited(t *testing.T) {
	s, d := newAppsService(t)
	stubHealth(t, func(string) (int, error) {
		d.containers[appContainer(relA)].state = "exited"
		return 0, errors.New("refused")
	})
	r, err := s.StartAppRelease(context.Background(), startReq(relA, 40001))
	if err != nil || r.GetHealthy() || r.GetReason() != "exited" {
		t.Fatalf("r = %v, err = %v", r, err)
	}
}

func TestStopAppKeepsLiveRelease(t *testing.T) {
	s, d := newAppsService(t)
	stubHealth(t, func(string) (int, error) { return 200, nil })
	for i, rid := range []string{relA, relB} {
		if _, err := s.StartAppRelease(context.Background(), startReq(rid, uint32(40001+i))); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.StopApp(context.Background(), &agentv1.StopAppRequest{Meta: meta(), App: appRef(), KeepReleaseId: relB})
	if err != nil || r.GetRemoved() != 1 {
		t.Fatalf("r = %v, err = %v", r, err)
	}
	if _, ok := d.containers[appContainer(relB)]; !ok || len(d.containers) != 1 {
		t.Fatalf("containers = %v", d.containers)
	}
	// Suspending the account stops it; removing the runtime removes it.
	if _, err := s.EnsureAccountRuntime(context.Background(), &agentv1.EnsureAccountRuntimeRequest{
		Meta: meta(), Account: ref("shop", 20010), HostPort: 30010, Suspended: true,
	}); err != nil {
		t.Fatal(err)
	}
	if d.containers[appContainer(relB)].state != "exited" {
		t.Fatal("app still running while suspended")
	}
	if _, err := s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil {
		t.Fatal(err)
	}
	if len(d.containers) != 0 {
		t.Fatalf("containers left: %v", d.containers)
	}
}

func TestValidGitURL(t *testing.T) {
	ok := []string{"https://github.com/acme/shop.git", "https://gitlab.example.com:8443/g/sub/repo", "https://8.8.8.8/a/b"}
	bad := []string{
		"http://github.com/a/b", "ssh://git@github.com/a/b", "https://github.com", "https://github.com/a b",
		"https://github.com/a/../b", "https://github.com/a?x=1", "https://[::1]/a", "https://192.168.1.1/a",
		"https://github.com:0/a", "https://github.com:08/a", "https://-x.com/a", "https://github.com/a\\b",
	}
	for _, u := range ok {
		if !ValidGitURL(u) {
			t.Errorf("%q refused", u)
		}
	}
	for _, u := range bad {
		if ValidGitURL(u) {
			t.Errorf("%q accepted", u)
		}
	}
}

func FuzzAgentGitInputs(f *testing.F) {
	f.Add("https://github.com/a/b.git", "main", "npm ci")
	f.Add("https://x.io:443/a/b", "feature/x", "a\tb")
	f.Fuzz(func(t *testing.T, u, b, c string) {
		if ValidGitURL(u) {
			if !strings.HasPrefix(u, "https://") || strings.ContainsAny(u, " \n#?@\\") {
				t.Fatalf("accepted %q", u)
			}
		}
		if ValidGitBranch(b) && (strings.HasPrefix(b, "-") || strings.Contains(b, "..")) {
			t.Fatalf("accepted branch %q", b)
		}
		if ValidAppCommand(c, true) && strings.ContainsAny(c, "\n\r\x00") {
			t.Fatalf("accepted command %q", c)
		}
	})
}
