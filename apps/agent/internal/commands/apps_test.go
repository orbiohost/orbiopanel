package commands

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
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
	s, h, d := newRuntimeService(t)
	s.Runtime.NodeImage = "orbiopanel/node:test"
	s.Runtime.NodeVersions = []string{"22", "24"}
	h.homeDir = t.TempDir()
	for _, rid := range []string{relA, relB} {
		mkRelease(t, s, rid)
	}
	return s, d
}

// mkRelease makes a built release folder in the test home.
func mkRelease(t *testing.T, s *Service, rid string) string {
	t.Helper()
	dir := filepath.Join(s.host.(*fakeHost).homeDir, "apps", "shop-api", "releases", rid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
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
		func(r *agentv1.BuildReleaseRequest) { r.Runtime = "php" },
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
	healthGet = func(_ context.Context, u, _ string) (int, error) { return fn(u) }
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
	c := d.containers[appContainer(relA, 40001)]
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
		d.containers[appContainer(relA, 40001)].state = "exited"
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
	if _, ok := d.containers[appContainer(relB, 40002)]; !ok || len(d.containers) != 1 {
		t.Fatalf("containers = %v", d.containers)
	}
	// Suspending the account stops it; removing the runtime removes it.
	if _, err := s.EnsureAccountRuntime(context.Background(), &agentv1.EnsureAccountRuntimeRequest{
		Meta: meta(), Account: ref("shop", 20010), HostPort: 30010, Suspended: true,
	}); err != nil {
		t.Fatal(err)
	}
	if d.containers[appContainer(relB, 40002)].state != "exited" {
		t.Fatal("app still running while suspended")
	}
	if _, err := s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil {
		t.Fatal(err)
	}
	if len(d.containers) != 0 {
		t.Fatalf("containers left: %v", d.containers)
	}
}

func TestStartAppReleaseEnvAndRestart(t *testing.T) {
	s, d := newAppsService(t)
	stubHealth(t, func(string) (int, error) { return 200, nil })
	req := startReq(relA, 40001)
	req.Env = []*agentv1.EnvVar{{Name: "DATABASE_URL", Value: "mysql://x"}, {Name: "NODE_ENV", Value: "staging"}}
	if _, err := s.StartAppRelease(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	env := d.containers[appContainer(relA, 40001)].spec.Env
	if !slices.Contains(env, "DATABASE_URL=mysql://x") || !slices.Contains(env, "NODE_ENV=staging") ||
		slices.Contains(env, "NODE_ENV=production") || !slices.Contains(env, "PORT=8080") {
		t.Fatalf("env = %q", env)
	}
	// The same release starts again next to itself (restart, rollback);
	// stopping the rest keeps only the new port.
	if _, err := s.StartAppRelease(context.Background(), startReq(relA, 40002)); err != nil {
		t.Fatal(err)
	}
	if len(d.containers) != 2 {
		t.Fatalf("containers = %v", d.containers)
	}
	r, err := s.StopApp(context.Background(), &agentv1.StopAppRequest{Meta: meta(), App: appRef(), KeepReleaseId: relA, KeepPort: 40002})
	if err != nil || r.GetRemoved() != 1 {
		t.Fatalf("r = %v, err = %v", r, err)
	}
	if _, ok := d.containers[appContainer(relA, 40002)]; !ok {
		t.Fatal("kept the wrong container")
	}
}

func TestStartAppReleaseRefusesBadEnvAndMissingRelease(t *testing.T) {
	s, d := newAppsService(t)
	stubHealth(t, func(string) (int, error) { return 200, nil })
	for _, v := range []*agentv1.EnvVar{
		{Name: "PORT", Value: "1"}, {Name: "path", Value: "/x"}, {Name: "ORBIO_CMD", Value: "x"}, {Name: "1X", Value: ""},
		{Name: "A-B", Value: ""}, {Name: "OK", Value: "a\x00b"}, {Name: "OK", Value: strings.Repeat("x", maxEnvValue+1)},
	} {
		req := startReq(relA, 40001)
		req.Env = []*agentv1.EnvVar{v}
		if _, err := s.StartAppRelease(context.Background(), req); status.Convert(err).Message() != "invalid_app_request" {
			t.Errorf("%s accepted: %v", v.GetName(), err)
		}
	}
	dup := startReq(relA, 40001)
	dup.Env = []*agentv1.EnvVar{{Name: "A", Value: "1"}, {Name: "A", Value: "2"}}
	if _, err := s.StartAppRelease(context.Background(), dup); err == nil {
		t.Error("duplicate name accepted")
	}
	const gone = "01a25e72-0000-7000-8000-000000000001"
	if _, err := s.StartAppRelease(context.Background(), startReq(gone, 40001)); status.Convert(err).Message() != "release_missing" {
		t.Fatalf("err = %v", err)
	}
	if len(d.containers) != 0 {
		t.Fatal("container created")
	}
}

func TestBuildReleasePassesEnv(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	req := buildReq()
	req.Env = []*agentv1.EnvVar{{Name: "NEXT_PUBLIC_API", Value: "https://api.example.com"}, {Name: "CI", Value: "false"}}
	if err := s.BuildRelease(req, &fakeBuildStream{ctx: context.Background()}); err != nil {
		t.Fatal(err)
	}
	for _, e := range d.execs {
		if e.Cmd[0] == appEntry && (!slices.Contains(e.Env, "NEXT_PUBLIC_API=https://api.example.com") ||
			!slices.Contains(e.Env, "CI=false") || slices.Contains(e.Env, "CI=true")) {
			t.Fatalf("env = %q", e.Env)
		}
		if slices.Contains(e.Cmd, "clone") && slices.ContainsFunc(e.Env, func(s string) bool { return strings.HasPrefix(s, "NEXT_PUBLIC") }) {
			t.Fatal("app variables reached Git")
		}
	}
}

func TestPruneReleases(t *testing.T) {
	s, _ := newAppsService(t)
	home := s.host.(*fakeHost).homeDir
	const old = "01a25e72-0000-7000-8000-000000000009"
	dir := mkRelease(t, s, old)
	if err := os.WriteFile(filepath.Join(dir, "server.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A link the customer planted, and a folder that is not a release.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rels := filepath.Join(home, "apps", "shop-api", "releases")
	if err := os.Symlink(outside, filepath.Join(rels, "01a25e72-0000-7000-8000-00000000000a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(rels, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := s.PruneReleases(context.Background(), &agentv1.PruneReleasesRequest{Meta: meta(), App: appRef(), Keep: []string{relA, relB}})
	if err != nil || r.GetRemoved() != 2 {
		t.Fatalf("r = %v, err = %v", r, err)
	}
	for _, n := range []string{relA, relB, "notes"} {
		if _, err := os.Stat(filepath.Join(rels, n)); err != nil {
			t.Errorf("%s removed", n)
		}
	}
	if _, err := os.Stat(filepath.Join(rels, old)); !errors.Is(err, fs.ErrNotExist) {
		t.Error("old release kept")
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatal("followed the link out of the home")
	}
	if _, err := s.PruneReleases(context.Background(), &agentv1.PruneReleasesRequest{Meta: meta(), App: appRef(), Keep: []string{"../x"}}); err == nil {
		t.Fatal("bad keep id accepted")
	}
}

type fakeLogStream struct {
	grpc.ServerStream
	ctx  context.Context
	msgs []*agentv1.AppLogsResponse
}

func (f *fakeLogStream) Context() context.Context { return f.ctx }
func (f *fakeLogStream) Send(m *agentv1.AppLogsResponse) error {
	f.msgs = append(f.msgs, m)
	return nil
}

func TestAppLogs(t *testing.T) {
	s, d := newAppsService(t)
	stubHealth(t, func(string) (int, error) { return 200, nil })
	if _, err := s.StartAppRelease(context.Background(), startReq(relA, 40001)); err != nil {
		t.Fatal(err)
	}
	if d.containers[appContainer(relA, 40001)].spec.LogFiles != 5 {
		t.Fatal("app logs not rotated over 5 files")
	}
	st := &fakeLogStream{ctx: context.Background()}
	req := &agentv1.AppLogsRequest{Meta: meta(), App: appRef(), ReleaseId: relA, Port: 40001, Tail: 200, Follow: true}
	if err := s.AppLogs(req, st); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(d.calls, "logs "+appContainer(relA, 40001)+" 200 true") {
		t.Fatalf("calls = %v", d.calls)
	}
	var got []string
	for _, m := range st.msgs {
		got = append(got, fmt.Sprintf("%v|%d|%s", m.GetStderr(), m.GetUnixNano(), m.GetText()))
	}
	want := []string{
		"false|" + fmt.Sprint(time.Date(2026, 12, 10, 8, 0, 0, 123456789, time.UTC).UnixNano()) + "|listening on 8080",
		"false|" + fmt.Sprint(time.Date(2026, 12, 10, 8, 0, 1, 0, time.UTC).UnixNano()) + "|GET / 200",
		"true|" + fmt.Sprint(time.Date(2026, 12, 10, 8, 0, 2, 0, time.UTC).UnixNano()) + "|warn: slow",
		"true|0|no time here",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("lines = %q", got)
	}
	// Another app's release, a stopped one, or bad input are refused.
	other := appRef()
	other.Id = "0193a5f0-0000-7000-8000-0000000000a9"
	for _, r := range []*agentv1.AppLogsRequest{
		{Meta: meta(), App: other, ReleaseId: relA, Port: 40001},
		{Meta: meta(), App: appRef(), ReleaseId: relB, Port: 40001},
		{Meta: meta(), App: appRef(), ReleaseId: relA, Port: 40002},
	} {
		if err := s.AppLogs(r, &fakeLogStream{ctx: context.Background()}); status.Convert(err).Message() != "app_not_running" {
			t.Errorf("%v: %v", r, err)
		}
	}
	if err := s.AppLogs(&agentv1.AppLogsRequest{Meta: meta(), App: appRef(), ReleaseId: relA, Port: 40001, Tail: 1001}, st); err == nil {
		t.Error("tail over 1000 accepted")
	}
}

func TestAccountMetricsApps(t *testing.T) {
	s, _ := newAppsService(t)
	stubHealth(t, func(string) (int, error) { return 200, nil })
	if _, err := s.StartAppRelease(context.Background(), startReq(relA, 40001)); err != nil {
		t.Fatal(err)
	}
	r, err := s.AccountMetrics(context.Background(), &agentv1.AccountMetricsRequest{Meta: meta()})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetApps()) != 1 || r.GetApps()[0].GetAppId() != appID || r.GetApps()[0].GetAccount() != "shop" ||
		r.GetApps()[0].GetContainer() != appContainer(relA, 40001) || r.GetApps()[0].GetCpuSeconds() != 2.5 {
		t.Fatalf("apps = %v", r.GetApps())
	}
	for _, a := range r.GetAccounts() {
		if a.GetAccount() != "shop" {
			t.Fatalf("app container counted as account %q", a.GetAccount())
		}
	}
}

func TestValidGitURL(t *testing.T) {
	ok := []string{"https://github.com/acme/shop.git", "https://gitlab.example.com:8443/g/sub/repo", "https://8.8.8.8/a/b"}
	bad := []string{
		"http://github.com/a/b", "ssh://github.com/a/b", "git@github.com:a/b?x", "https://github.com", "https://github.com/a b",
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
		if ValidEnvName(b) && (strings.ContainsAny(b, "=-./ \x00") || strings.EqualFold(b, "PORT") || strings.HasPrefix(strings.ToUpper(b), "ORBIO_")) {
			t.Fatalf("accepted variable %q", b)
		}
	})
}

func pythonService(t *testing.T) (*Service, *fakeDocker) {
	t.Helper()
	s, d := newAppsService(t)
	s.Runtime.PythonImage = "orbiopanel/python:test"
	s.Runtime.PythonVersions = []string{"3.12", "3.13"}
	return s, d
}

func TestBuildReleasePython(t *testing.T) {
	s, d := pythonService(t)
	var spec ctrSpec
	d.execFn = func(name string, e execSpec) (execResult, error) {
		spec = d.containers[name].spec
		return okExec(name, e)
	}
	req := buildReq()
	req.Runtime, req.RuntimeVersion = "python", "3.13"
	req.BuildCmd, req.ReleaseCmd = "pip install -r requirements.txt", "python manage.py migrate --noinput"
	if err := s.BuildRelease(req, &fakeBuildStream{ctx: context.Background()}); err != nil {
		t.Fatal(err)
	}
	if spec.ImageRef != "orbiopanel/python:test" || !spec.ReadOnly || spec.User != "20010:20011" {
		t.Fatalf("spec = %+v", spec)
	}
	var build, release *execSpec
	for i, e := range d.execs {
		if e.Cmd[0] == appEntry && slices.Contains(e.Env, "ORBIO_CMD=pip install -r requirements.txt") {
			build = &d.execs[i]
		}
		if e.Cmd[0] == appEntry && slices.Contains(e.Env, "ORBIO_CMD=python manage.py migrate --noinput") {
			release = &d.execs[i]
		}
	}
	if build == nil || release == nil || !slices.Contains(build.Env, "ORBIO_PYTHON_VERSION=3.13") ||
		!slices.Contains(build.Env, "PYTHONUNBUFFERED=1") || slices.ContainsFunc(build.Env, func(v string) bool {
		return strings.HasPrefix(v, "npm_config_") || strings.HasPrefix(v, "ORBIO_NODE_VERSION=")
	}) || !slices.Contains(release.Env, "FORWARDED_ALLOW_IPS=*") || slices.Contains(release.Env, "NODE_ENV=production") {
		t.Fatalf("build = %+v, release = %+v", build, release)
	}
}

func TestStartAppReleasePython(t *testing.T) {
	s, d := pythonService(t)
	stubHealth(t, func(string) (int, error) { return 200, nil })
	req := startReq(relA, 40001)
	req.Runtime, req.RuntimeVersion, req.StartCmd = "python", "3.12", "gunicorn app:app"
	req.Env = []*agentv1.EnvVar{{Name: "FORWARDED_ALLOW_IPS", Value: "10.0.0.1"}}
	if _, err := s.StartAppRelease(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	sp := d.containers[appContainer(relA, 40001)].spec
	if sp.ImageRef != "orbiopanel/python:test" || !slices.Contains(sp.Env, "ORBIO_PYTHON_VERSION=3.12") ||
		!slices.Contains(sp.Env, "PYTHONUNBUFFERED=1") || !slices.Contains(sp.Env, "FORWARDED_ALLOW_IPS=10.0.0.1") ||
		slices.Contains(sp.Env, "FORWARDED_ALLOW_IPS=*") || slices.Contains(sp.Env, "NODE_ENV=production") {
		t.Fatalf("spec = %+v", sp)
	}
}

func TestAppRuntimeChoice(t *testing.T) {
	// Python not configured: its apps are unavailable, Node.js ones work.
	s, _ := newAppsService(t)
	req := buildReq()
	req.Runtime, req.RuntimeVersion = "python", "3.13"
	wantMsg(t, s.BuildRelease(req, &fakeBuildStream{ctx: context.Background()}), "apps_unavailable")
	// Only Python configured: Node.js apps are unavailable.
	s, _ = pythonService(t)
	s.Runtime.NodeImage = ""
	wantMsg(t, s.BuildRelease(buildReq(), &fakeBuildStream{ctx: context.Background()}), "apps_unavailable")
	// A version or runtime the agent does not offer.
	s, _ = pythonService(t)
	for _, rv := range [][2]string{{"python", "3.15"}, {"python", "24"}, {"node", "3.13"}, {"php", "8.4"}, {"", ""}} {
		req := buildReq()
		req.Runtime, req.RuntimeVersion = rv[0], rv[1]
		wantMsg(t, s.BuildRelease(req, &fakeBuildStream{ctx: context.Background()}), "invalid_app_request")
	}
	if got := s.appVersions("python"); !slices.Equal(got, []string{"3.12", "3.13"}) {
		t.Fatalf("python versions = %v", got)
	}
}

func TestStartAppReleaseHealthHost(t *testing.T) {
	s, _ := newAppsService(t)
	old, oldEvery := healthGet, healthEvery
	var host string
	healthGet = func(_ context.Context, _, h string) (int, error) { host = h; return 200, nil }
	healthEvery = time.Millisecond
	t.Cleanup(func() { healthGet, healthEvery = old, oldEvery })
	req := startReq(relA, 40001)
	req.HealthHost = "shop.example.com"
	if _, err := s.StartAppRelease(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if host != "shop.example.com" {
		t.Fatalf("health host = %q", host)
	}
	for _, bad := range []string{"-bad.example.com", "shop.example.com:80", "a b", "shop.example.com\r\nX: y"} {
		req := startReq(relB, 40002)
		req.HealthHost = bad
		if _, err := s.StartAppRelease(context.Background(), req); err == nil {
			t.Errorf("health host %q accepted", bad)
		}
	}
}

func TestParsePythonVersions(t *testing.T) {
	got, err := ParsePythonVersions(" 3.12, 3.13,,3.12 ")
	if err != nil || !slices.Equal(got, []string{"3.12", "3.13"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"3", "3.x", "2.7", "3.13.1", "../3.13"} {
		if _, err := ParsePythonVersions(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRubyRuntime(t *testing.T) {
	s, d := newAppsService(t)
	s.Runtime.RubyImage = "orbiopanel/ruby:test"
	s.Runtime.RubyVersions = []string{"3.4", "4.0"}
	var spec ctrSpec
	d.execFn = func(name string, e execSpec) (execResult, error) {
		spec = d.containers[name].spec
		return okExec(name, e)
	}
	req := buildReq()
	req.Runtime, req.RuntimeVersion = "ruby", "4.0"
	req.BuildCmd, req.ReleaseCmd = "bundle install && bundle exec rails assets:precompile", "bundle exec rails db:migrate"
	req.Env = []*agentv1.EnvVar{{Name: "SECRET_KEY_BASE", Value: "s3cret"}}
	if err := s.BuildRelease(req, &fakeBuildStream{ctx: context.Background()}); err != nil {
		t.Fatal(err)
	}
	if spec.ImageRef != "orbiopanel/ruby:test" {
		t.Fatalf("image = %q", spec.ImageRef)
	}
	var build *execSpec
	for i, e := range d.execs {
		if e.Cmd[0] == appEntry && slices.Contains(e.Env, "ORBIO_CMD="+req.BuildCmd) {
			build = &d.execs[i]
		}
	}
	if build == nil || !slices.Contains(build.Env, "ORBIO_RUBY_VERSION=4.0") || !slices.Contains(build.Env, "RAILS_ENV=production") ||
		!slices.Contains(build.Env, "SECRET_KEY_BASE_DUMMY=1") || !slices.Contains(build.Env, "SECRET_KEY_BASE=s3cret") {
		t.Fatalf("build = %+v", build)
	}

	stubHealth(t, func(string) (int, error) { return 200, nil })
	st := startReq(relA, 40001)
	st.Runtime, st.RuntimeVersion, st.StartCmd = "ruby", "3.4", "bundle exec puma -C config/puma.rb"
	if _, err := s.StartAppRelease(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	env := d.containers[appContainer(relA, 40001)].spec.Env
	// The dummy secret is for builds only; the app runs with its own.
	if !slices.Contains(env, "ORBIO_RUBY_VERSION=3.4") || !slices.Contains(env, "RACK_ENV=production") ||
		slices.Contains(env, "SECRET_KEY_BASE_DUMMY=1") || slices.Contains(env, "NODE_ENV=production") {
		t.Fatalf("env = %q", env)
	}

	got, err := ParseRubyVersions("3.4, 4.0,3.4")
	if err != nil || !slices.Equal(got, []string{"3.4", "4.0"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"3", "3.4.1", "2.7", "10.0", "x"} {
		if _, err := ParseRubyVersions(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

const (
	testDeployKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----\n"
	testHostKey   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
)

func sshBuildReq() *agentv1.BuildReleaseRequest {
	r := buildReq()
	r.GitUrl = "git@github.com:acme/private-api.git"
	r.DeployKey = []byte(testDeployKey)
	return r
}

func TestBuildReleaseSSHFirstConnection(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = func(name string, e execSpec) (execResult, error) {
		if slices.Equal(e.Cmd, []string{"cat", "--", gitSSHDir + "/known_hosts"}) {
			return execResult{Stdout: []byte("github.com " + testHostKey + "\n")}, nil
		}
		return okExec(name, e)
	}
	st := &fakeBuildStream{ctx: context.Background()}
	if err := s.BuildRelease(sshBuildReq(), st); err != nil {
		t.Fatal(err)
	}
	if got := st.msgs[len(st.msgs)-1].GetResult().GetGitHostKey(); got != testHostKey {
		t.Fatalf("host key = %q", got)
	}
	keyAt, dropAt, cloneAt, buildAt := -1, -1, -1, -1
	for i, e := range d.execs {
		switch {
		case len(e.Cmd) == 3 && e.Cmd[2] == "umask 077 && exec cat > "+gitSSHDir+"/id":
			keyAt = i
			if string(e.Stdin) != testDeployKey || e.User != "20010:20011" {
				t.Errorf("key written as %q with %q", e.User, e.Stdin)
			}
		case slices.Equal(e.Cmd, []string{"rm", "-rf", "--", gitSSHDir}):
			if dropAt < 0 {
				dropAt = i
			}
		case slices.Contains(e.Cmd, "clone"):
			cloneAt = i
			ssh := ""
			for _, v := range e.Env {
				if strings.HasPrefix(v, "GIT_SSH_COMMAND=") {
					ssh = v
				}
			}
			for _, want := range []string{"StrictHostKeyChecking=accept-new", "-F /dev/null", "IdentitiesOnly=yes", "BatchMode=yes", "ProxyCommand=none", "IdentityAgent=none"} {
				if !strings.Contains(ssh, want) {
					t.Errorf("ssh command %q lacks %q", ssh, want)
				}
			}
			if !slices.Contains(e.Cmd, "protocol.ssh.allow=always") || e.Cmd[slices.Index(e.Cmd, "--")+1] != "git@github.com:acme/private-api.git" {
				t.Errorf("clone argv = %q", e.Cmd)
			}
		case e.Cmd[0] == appEntry && buildAt < 0:
			buildAt = i
			for _, v := range e.Env {
				if strings.HasPrefix(v, "GIT_SSH") {
					t.Errorf("build command got %q", v)
				}
			}
		}
	}
	// The key is there for the clone and gone before the customer's build.
	if keyAt < 0 || keyAt > cloneAt || cloneAt > dropAt || dropAt > buildAt {
		t.Fatalf("order key=%d clone=%d drop=%d build=%d", keyAt, cloneAt, dropAt, buildAt)
	}
}

func TestBuildReleaseSSHPinnedHostKey(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	req := sshBuildReq()
	req.GitUrl = "ssh://git@git.example.com:2222/acme/api.git"
	req.GitHostKey = testHostKey
	st := &fakeBuildStream{ctx: context.Background()}
	if err := s.BuildRelease(req, st); err != nil {
		t.Fatal(err)
	}
	if got := st.msgs[len(st.msgs)-1].GetResult().GetGitHostKey(); got != "" {
		t.Fatalf("pinned build returned host key %q", got)
	}
	var known string
	var strict bool
	for _, e := range d.execs {
		if len(e.Cmd) == 3 && strings.HasSuffix(e.Cmd[2], "/known_hosts") {
			known = string(e.Stdin)
		}
		if slices.Contains(e.Cmd, "clone") {
			strict = slices.Contains(e.Env, "GIT_SSH_COMMAND="+gitSSHCommand(true))
		}
	}
	if known != "[git.example.com]:2222 "+testHostKey+"\n" || !strict {
		t.Fatalf("known_hosts = %q, strict = %v", known, strict)
	}
}

func TestBuildReleaseSSHRefusesBadInput(t *testing.T) {
	s, d := newAppsService(t)
	d.execFn = okExec
	bad := []func(r *agentv1.BuildReleaseRequest){
		func(r *agentv1.BuildReleaseRequest) { r.DeployKey = nil },                                   // ssh without a key
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "https://github.com/acme/api.git" },        // a key for https
		func(r *agentv1.BuildReleaseRequest) { r.DeployKey = []byte("not a key") },                   // not OpenSSH
		func(r *agentv1.BuildReleaseRequest) { r.GitHostKey = "ssh-ed25519 AAAA\nevil.com ssh-rsa" }, // a second line
		func(r *agentv1.BuildReleaseRequest) { r.GitHostKey = "ssh-dss AAAAB3NzaC1kc3MAAACBAP" },     // old key type
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "git@10.0.0.1:acme/api.git" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "git@localhost:acme/api.git" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "git@github.com:-oProxyCommand=id" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "ssh://git:pw@github.com/acme/api.git" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "ssh://github.com/acme/api.git" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "git@github.com:../etc/passwd" },
		func(r *agentv1.BuildReleaseRequest) { r.GitUrl = "-oProxyCommand=id@github.com:a/b" },
	}
	for i, mut := range bad {
		r := sshBuildReq()
		mut(r)
		if err := s.BuildRelease(r, &fakeBuildStream{ctx: context.Background()}); err == nil || !strings.Contains(err.Error(), "invalid_") {
			t.Errorf("case %d: err = %v", i, err)
		}
	}
	if len(d.calls) != 0 {
		t.Fatalf("docker used: %v", d.calls)
	}
}

func TestValidGitURLSSH(t *testing.T) {
	for _, u := range []string{"git@github.com:acme/api.git", "ssh://git@github.com/acme/api.git", "ssh://git@git.example.com:2222/a/b", "deploy@gitlab.example.org:group/sub/repo"} {
		if h, _, ok := sshGitTarget(u); !ok || h == "" {
			t.Errorf("%q refused", u)
		}
	}
	for _, u := range []string{"github.com:acme/api.git", "git@github.com", "git@@github.com:a", "ssh://git@[::1]/a", "git@github.com:a/b?x", "file:///etc", "git@github.com:/abs"} {
		if _, _, ok := sshGitTarget(u); ok {
			t.Errorf("%q accepted", u)
		}
	}
}
