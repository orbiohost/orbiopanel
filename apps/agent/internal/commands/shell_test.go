package commands

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

type fakeShellStream struct {
	grpc.ServerStream
	ctx context.Context
	in  chan *agentv1.OpenShellRequest
	out chan *agentv1.OpenShellResponse
}

func (f *fakeShellStream) Context() context.Context { return f.ctx }

func (f *fakeShellStream) Recv() (*agentv1.OpenShellRequest, error) {
	select {
	case m, ok := <-f.in:
		if !ok {
			return nil, io.EOF
		}
		return m, nil
	case <-f.ctx.Done():
		return nil, f.ctx.Err()
	}
}

func (f *fakeShellStream) Send(m *agentv1.OpenShellResponse) error {
	f.out <- m
	return nil
}

type fakeTTY struct {
	outR   *io.PipeReader
	outW   *io.PipeWriter
	input  chan []byte
	sizes  chan [2]uint
	code   int
	once   sync.Once
	closed chan struct{}
}

func newFakeTTY() *fakeTTY {
	r, w := io.Pipe()
	return &fakeTTY{outR: r, outW: w, input: make(chan []byte, 8), sizes: make(chan [2]uint, 8), closed: make(chan struct{})}
}

func (t *fakeTTY) Read(p []byte) (int, error)  { return t.outR.Read(p) }
func (t *fakeTTY) Write(p []byte) (int, error) { t.input <- slices.Clone(p); return len(p), nil }
func (t *fakeTTY) Close() error {
	t.once.Do(func() { _ = t.outW.Close(); close(t.closed) })
	return nil
}
func (t *fakeTTY) Resize(_ context.Context, c, r uint) error { t.sizes <- [2]uint{c, r}; return nil }
func (t *fakeTTY) ExitCode(context.Context) (int, error)     { return t.code, nil }

// shellFixture is an account "shop" with a running container and a fake
// terminal; run starts OpenShell and returns its stream and result.
type shellFixture struct {
	s    *Service
	d    *fakeDocker
	tty  *fakeTTY
	spec ttySpec
}

func newShellFixture(t *testing.T) *shellFixture {
	t.Helper()
	s, _, d := newRuntimeService(t)
	d.containers["orbio-shop"] = &fakeCtr{state: "running"}
	f := &shellFixture{s: s, d: d, tty: newFakeTTY()}
	d.ttyFn = func(_ string, spec ttySpec) (ttyConn, error) { f.spec = spec; return f.tty, nil }
	d.execFn = func(string, execSpec) (execResult, error) { return execResult{}, nil }
	return f
}

func (f *shellFixture) run(t *testing.T, first *agentv1.OpenShellRequest) (*fakeShellStream, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := &fakeShellStream{ctx: ctx, in: make(chan *agentv1.OpenShellRequest, 8), out: make(chan *agentv1.OpenShellResponse, 64)}
	st.in <- first
	done := make(chan error, 1)
	go func() { done <- f.s.OpenShell(st) }()
	return st, done
}

func openMsg(account *agentv1.AccountRef, cols, rows uint32) *agentv1.OpenShellRequest {
	return &agentv1.OpenShellRequest{Meta: meta(), Msg: &agentv1.OpenShellRequest_Open{Open: &agentv1.ShellOpen{Account: account, Cols: cols, Rows: rows}}}
}

func next(t *testing.T, st *fakeShellStream) *agentv1.OpenShellResponse {
	t.Helper()
	select {
	case m := <-st.out:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no output")
		return nil
	}
}

func wait(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("OpenShell did not return")
		return nil
	}
}

func TestOpenShellRunsAsAccountInItsContainer(t *testing.T) {
	f := newShellFixture(t)
	st, done := f.run(t, openMsg(ref("shop", 20010), 120, 40))
	if !next(t, st).GetStarted() {
		t.Fatal("first message is not started")
	}
	if !slices.Contains(f.d.calls, "tty orbio-shop") {
		t.Fatalf("calls = %v", f.d.calls)
	}
	sp := f.spec
	if sp.User != "20010:20011" || sp.WorkDir != "/home/site" || sp.Cols != 120 || sp.Rows != 40 {
		t.Fatalf("spec = %+v", sp)
	}
	for _, e := range []string{"HOME=/home/site", "TERM=xterm-256color", "ORBIO_ACCOUNT=shop"} {
		if !slices.Contains(sp.Env, e) {
			t.Errorf("env lacks %s: %v", e, sp.Env)
		}
	}

	st.in <- &agentv1.OpenShellRequest{Msg: &agentv1.OpenShellRequest_Data{Data: []byte("id -u\n")}}
	if got := <-f.tty.input; string(got) != "id -u\n" {
		t.Fatalf("input = %q", got)
	}
	st.in <- &agentv1.OpenShellRequest{Msg: &agentv1.OpenShellRequest_Resize{Resize: &agentv1.ShellResize{Cols: 100, Rows: 30}}}
	if got := <-f.tty.sizes; got != [2]uint{100, 30} {
		t.Fatalf("resize = %v", got)
	}
	go func() { _, _ = f.tty.outW.Write([]byte("20010\r\n")) }()
	if got := next(t, st); string(got.GetData()) != "20010\r\n" {
		t.Fatalf("output = %v", got)
	}

	// The shell exits by itself: its code is reported, and the clean-up only
	// removes the PID file.
	f.tty.code = 3
	_ = f.tty.outW.Close()
	if got := next(t, st); got.GetExit() == nil || got.GetExit().GetCode() != 3 {
		t.Fatalf("exit = %v", got)
	}
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	last := f.d.execs[len(f.d.execs)-1]
	if last.User != "20010:20011" || strings.Contains(strings.Join(last.Cmd, " "), "kill") {
		t.Fatalf("clean-up after exit = %+v", last)
	}
}

func TestOpenShellHangsUpWhenTheClientLeaves(t *testing.T) {
	f := newShellFixture(t)
	st, done := f.run(t, openMsg(ref("shop", 20010), 0, 0))
	next(t, st)
	if f.spec.Cols != 80 || f.spec.Rows != 24 {
		t.Fatalf("default size = %dx%d", f.spec.Cols, f.spec.Rows)
	}
	close(st.in)
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.tty.closed:
	default:
		t.Fatal("terminal not closed")
	}
	last := f.d.execs[len(f.d.execs)-1]
	pidFile := f.spec.Cmd[len(f.spec.Cmd)-1]
	if last.User != "20010:20011" || !strings.Contains(strings.Join(last.Cmd, " "), "kill -HUP") || last.Cmd[len(last.Cmd)-1] != pidFile {
		t.Fatalf("clean-up = %+v (pid file %s)", last, pidFile)
	}
}

func TestOpenShellRefuses(t *testing.T) {
	cases := map[string]struct {
		first *agentv1.OpenShellRequest
		edit  func(*shellFixture)
		code  string
	}{
		"first message not open": {first: &agentv1.OpenShellRequest{Meta: meta(), Msg: &agentv1.OpenShellRequest_Data{Data: []byte("x")}}, code: "invalid_shell_request"},
		"too wide":               {first: openMsg(ref("shop", 20010), 5000, 24), code: "invalid_shell_request"},
		"uid mismatch":           {first: openMsg(ref("shop", 20011), 80, 24), code: "account_conflict"},
		"bad account":            {first: openMsg(ref("../x", 20010), 80, 24), code: "invalid_account"},
		"stopped container": {first: openMsg(ref("shop", 20010), 80, 24), code: "runtime_not_running",
			edit: func(f *shellFixture) { f.d.containers["orbio-shop"].state = "exited" }},
		"too many shells": {first: openMsg(ref("shop", 20010), 80, 24), code: "shell_busy",
			edit: func(f *shellFixture) {
				for range shellPerAccount {
					release, err := takeShellSlot("shop")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(release)
				}
			}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newShellFixture(t)
			if c.edit != nil {
				c.edit(f)
			}
			_, done := f.run(t, c.first)
			if err := wait(t, done); !isStatus(err, c.code) {
				t.Fatalf("got %v, want %s", err, c.code)
			}
			if slices.Contains(f.d.calls, "tty orbio-shop") {
				t.Fatal("a shell was started")
			}
		})
	}
}

func TestOpenShellRefusesOversizedInput(t *testing.T) {
	f := newShellFixture(t)
	st, done := f.run(t, openMsg(ref("shop", 20010), 80, 24))
	next(t, st)
	st.in <- &agentv1.OpenShellRequest{Msg: &agentv1.OpenShellRequest_Data{Data: make([]byte, shellMaxInput+1)}}
	if err := wait(t, done); !isStatus(err, "invalid_shell_request") {
		t.Fatalf("got %v", err)
	}
	select {
	case <-f.tty.closed:
	default:
		t.Fatal("terminal not closed")
	}
}

// The PID file name is passed as $0, never pasted into the script.
func TestShellCommandsQuoteNothing(t *testing.T) {
	const pf = "/tmp/.orbio-shell-$(reboot)"
	for _, cmd := range [][]string{shellCmd(pf), shellCleanupCmd(pf, true), shellCleanupCmd(pf, false)} {
		if cmd[len(cmd)-1] != pf || strings.Contains(cmd[len(cmd)-2], pf) {
			t.Fatalf("cmd = %q", cmd)
		}
	}
}

func isStatus(err error, code string) bool {
	st, ok := status.FromError(err)
	return err != nil && ok && st.Message() == code
}
