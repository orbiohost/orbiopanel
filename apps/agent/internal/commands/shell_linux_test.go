//go:build linux

package commands

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// TestLinuxShell opens real shells in a real account container: they run as
// the account's uid in its home, and leaving hangs up the jobs they started.
// Needs ORBIO_TEST_OLS_IMAGE.
func TestLinuxShell(t *testing.T) {
	image := os.Getenv("ORBIO_TEST_OLS_IMAGE")
	if image == "" {
		t.Skip("set ORBIO_TEST_OLS_IMAGE")
	}
	base := needRoot(t)
	must(t, os.Chmod(filepath.Dir(base), 0o711))
	must(t, os.Chmod(base, 0o711))
	docker, err := NewDocker("")
	must(t, err)
	defer docker.Close()
	acc := AccountConfig{Root: filepath.Join(base, "accounts"), UIDMin: 59900, UIDMax: 59999}
	rt := RuntimeConfig{Root: filepath.Join(base, "runtime"), Image: image, PHPVersions: []string{"8.3", "8.4", "8.5", "8.6"}}
	s := New(acc, rt, EdgeConfig{}, FilesConfig{}, docker)

	ctx := context.Background()
	const uid, port = 59977, 39977
	account := ref("zstest", uid)
	_, err = s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: account})
	must(t, err)
	t.Cleanup(func() {
		_, _ = s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: account})
		_, _ = s.DeleteAccount(context.Background(), &agentv1.DeleteAccountRequest{Meta: meta(), Account: account})
	})
	_, err = s.EnsureAccountRuntime(ctx, &agentv1.EnsureAccountRuntimeRequest{Meta: meta(), Account: account, HostPort: port, Vhosts: []*agentv1.Vhost{
		{Id: siteA, Domains: []string{"sh.zstest.test"}, DocRoot: "sites/sh/public", PhpVersion: "8.4"},
	}})
	must(t, err)

	open := func() (*fakeShellStream, chan error, context.CancelFunc) {
		sctx, cancel := context.WithCancel(ctx)
		st := &fakeShellStream{ctx: sctx, in: make(chan *agentv1.OpenShellRequest, 8), out: make(chan *agentv1.OpenShellResponse, 256)}
		st.in <- openMsg(account, 100, 30)
		done := make(chan error, 1)
		go func() { done <- s.OpenShell(st) }()
		return st, done, cancel
	}
	send := func(st *fakeShellStream, line string) {
		st.in <- &agentv1.OpenShellRequest{Msg: &agentv1.OpenShellRequest_Data{Data: []byte(line)}}
	}
	// readUntil collects output until it contains want (or the shell exits).
	readUntil := func(st *fakeShellStream, want string) (string, *agentv1.ShellExit) {
		t.Helper()
		var out strings.Builder
		deadline := time.After(20 * time.Second)
		for {
			select {
			case m := <-st.out:
				if e := m.GetExit(); e != nil {
					return out.String(), e
				}
				out.Write(m.GetData())
				if want != "" && strings.Contains(out.String(), want) {
					return out.String(), nil
				}
			case <-deadline:
				t.Fatalf("waiting for %q, got:\n%s", want, out.String())
			}
		}
	}
	// running lists the command lines of the container's processes.
	running := func() string {
		r, err := docker.exec(ctx, containerName("zstest"), execSpec{
			User: "59977:59977", MaxStdout: 1 << 16, MaxStderr: 1 << 10,
			Cmd: []string{"/bin/sh", "-c", `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline" 2>/dev/null; echo; done`},
		})
		must(t, err)
		return string(r.Stdout)
	}

	st, done, cancel := open()
	defer cancel()
	if m := <-st.out; !m.GetStarted() {
		t.Fatalf("first message = %v", m)
	}
	send(st, "echo U=$(id -u) H=$HOME D=$(pwd); ls sites; sleep 4242 & echo MARK-$((6*7))\n")
	out, _ := readUntil(st, "MARK-42")
	for _, want := range []string{"U=59977", "H=/home/site", "D=/home/site", "sh"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "zstest:") {
		t.Errorf("prompt does not name the account:\n%s", out)
	}
	if !strings.Contains(running(), "sleep 4242") {
		t.Fatal("background job not running")
	}
	// Leaving (the API closes its side) hangs up the shell and its jobs.
	close(st.in)
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("OpenShell did not return")
	}
	if ps := running(); strings.Contains(ps, "sleep 4242") || strings.Contains(ps, "--rcfile") {
		t.Fatalf("left behind:\n%s", ps)
	}

	// A shell that exits reports its code.
	st, done, cancel2 := open()
	defer cancel2()
	<-st.out
	send(st, "exit 7\n")
	if _, e := readUntil(st, ""); e == nil || e.GetCode() != 7 {
		t.Fatalf("exit = %v", e)
	}
	must(t, <-done)
	r, err := docker.exec(ctx, containerName("zstest"), execSpec{User: "59977:59977", Cmd: []string{"/bin/sh", "-c", "ls -a /tmp"}, MaxStdout: 4096, MaxStderr: 1024})
	must(t, err)
	if strings.Contains(string(r.Stdout), ".orbio-shell-") {
		t.Fatalf("PID files left in /tmp: %s", r.Stdout)
	}
}
