package commands

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// The web terminal (PLAN P1-D10): an interactive shell inside the account's
// container, as the account's uid. The API decides who may open one and for
// how long; the agent only makes sure it is the right container and user,
// bounds what one session can cost, and cleans up after it.

const (
	shellMaxInput   = 64 << 10
	shellMaxCols    = 1000
	shellMaxRows    = 500
	shellPerAccount = 4
	// shellMaxDuration backs up the API's own limits.
	shellMaxDuration = 12 * time.Hour
	shellReadBuf     = 32 << 10
	// shellRC is the start-up file the site image ships for the terminal.
	shellRC = "/usr/local/lib/orbio/shellrc"
)

var (
	errShellRequest    = status.Error(codes.InvalidArgument, "invalid_shell_request")
	errShellBusy       = status.Error(codes.ResourceExhausted, "shell_busy")
	errShellNotRunning = status.Error(codes.FailedPrecondition, "runtime_not_running")
)

// ttySpec is an interactive command with a terminal.
type ttySpec struct {
	User       string // "uid:gid"; never empty
	Cmd, Env   []string
	WorkDir    string
	Cols, Rows uint
}

// ttyConn is a running command with a terminal: reads are its output,
// writes its input.
type ttyConn interface {
	io.ReadWriteCloser
	Resize(ctx context.Context, cols, rows uint) error
	// ExitCode waits briefly for the command to be reported finished.
	ExitCode(ctx context.Context) (int, error)
}

var shellSlots = struct {
	sync.Mutex
	n map[string]int
}{n: map[string]int{}}

// takeShellSlot reserves one of the account's shells; the returned func
// gives it back.
func takeShellSlot(name string) (func(), error) {
	shellSlots.Lock()
	defer shellSlots.Unlock()
	if shellSlots.n[name] >= shellPerAccount {
		return nil, errShellBusy
	}
	shellSlots.n[name]++
	return func() {
		shellSlots.Lock()
		defer shellSlots.Unlock()
		if shellSlots.n[name]--; shellSlots.n[name] <= 0 {
			delete(shellSlots.n, name)
		}
	}, nil
}

// termSize validates a terminal size; 0 means the default.
func termSize(cols, rows uint32) (uint, uint, bool) {
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	if cols > shellMaxCols || rows > shellMaxRows {
		return 0, 0, false
	}
	return uint(cols), uint(rows), true
}

// shellCmd starts bash with the image's start-up file, after writing the
// shell's PID to pidFile so it can be hung up later. $0 is the file name,
// so no value is ever pasted into the script.
func shellCmd(pidFile string) []string {
	return []string{"/bin/sh", "-c", `echo "$$" > "$0" && exec /bin/bash --rcfile ` + shellRC + ` -i`, pidFile}
}

// shellCleanupCmd hangs up the shell (bash passes SIGHUP on to its jobs),
// then kills it if it is still there, and removes the PID file. It runs as
// the account's user, so it can only reach that user's processes.
func shellCleanupCmd(pidFile string, kill bool) []string {
	script := `rm -f "$0"`
	if kill {
		script = `p=$(cat "$0" 2>/dev/null); rm -f "$0"
case "$p" in ''|*[!0-9]*) exit 0;; esac
kill -HUP "$p" 2>/dev/null || exit 0
i=0; while [ $i -lt 20 ] && kill -0 "$p" 2>/dev/null; do sleep 0.1; i=$((i+1)); done
kill -KILL "$p" 2>/dev/null; exit 0`
	}
	return []string{"timeout", "-k", "2", "10", "/bin/sh", "-c", script, pidFile}
}

// OpenShell runs an interactive shell in the account's container.
func (s *Service) OpenShell(stream grpc.BidiStreamingServer[agentv1.OpenShellRequest, agentv1.OpenShellResponse]) error {
	ctx, cancel := context.WithTimeout(stream.Context(), shellMaxDuration)
	defer cancel()
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	open := first.GetOpen()
	if open == nil {
		return errShellRequest
	}
	cols, rows, ok := termSize(open.GetCols(), open.GetRows())
	if !ok {
		return errShellRequest
	}
	acct, err := s.runningAccount(ctx, open.GetAccount(), errShellNotRunning)
	if err != nil {
		return err
	}
	release, err := takeShellSlot(acct.name)
	if err != nil {
		return err
	}
	defer release()

	user := strconv.FormatUint(uint64(acct.uid), 10) + ":" + strconv.FormatUint(uint64(acct.gid), 10)
	pidFile := "/tmp/.orbio-shell-" + randHex(8)
	ctr := containerName(acct.name)
	tty, err := s.docker.tty(ctx, ctr, ttySpec{
		User: user, Cmd: shellCmd(pidFile), WorkDir: ctrHome, Cols: cols, Rows: rows,
		Env: []string{
			"HOME=" + ctrHome, "TERM=xterm-256color", "LANG=C.UTF-8", "LC_ALL=C.UTF-8",
			"USER=" + acct.name, "LOGNAME=" + acct.name, "ORBIO_ACCOUNT=" + acct.name,
		},
	})
	if err != nil {
		return dockerFailure(err, "exec")
	}
	ended := false // the shell exited by itself
	defer func() {
		_ = tty.Close()
		// The stream's context may be gone; the cleanup gets its own.
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer ccancel()
		_, _ = s.docker.exec(cctx, ctr, execSpec{User: user, Cmd: shellCleanupCmd(pidFile, !ended), MaxStdout: 1024, MaxStderr: 1024})
	}()

	if err := stream.Send(&agentv1.OpenShellResponse{Msg: &agentv1.OpenShellResponse_Started{Started: true}}); err != nil {
		return err
	}

	// Only this goroutine calls Send. One goroutine reads the terminal and
	// one reads the stream; quit releases the first when we stop early.
	quit := make(chan struct{})
	defer close(quit)
	out := make(chan []byte)
	go func() {
		defer close(out)
		for {
			buf := make([]byte, shellReadBuf)
			n, err := tty.Read(buf)
			if n > 0 {
				select {
				case out <- buf[:n]:
				case <-quit:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	in := make(chan error, 1)
	go func() { in <- shellInput(ctx, stream, tty) }()

	for {
		select {
		case b, ok := <-out:
			if !ok {
				ended = true
				code, err := tty.ExitCode(ctx)
				if err != nil {
					code = -1
				}
				return stream.Send(&agentv1.OpenShellResponse{Msg: &agentv1.OpenShellResponse_Exit{Exit: &agentv1.ShellExit{Code: int32(code)}}}) //nolint:gosec,forbidigo // a protobuf field, not os.Exit; exit codes are small
			}
			if err := stream.Send(&agentv1.OpenShellResponse{Msg: &agentv1.OpenShellResponse_Data{Data: b}}); err != nil {
				return err
			}
		case err := <-in:
			if errors.Is(err, io.EOF) {
				return nil // the API closed its side
			}
			return err
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		}
	}
}

// shellInput forwards keystrokes and size changes until the stream ends.
func shellInput(ctx context.Context, stream grpc.BidiStreamingServer[agentv1.OpenShellRequest, agentv1.OpenShellResponse], tty ttyConn) error {
	for {
		m, err := stream.Recv()
		if err != nil {
			return err
		}
		switch msg := m.GetMsg().(type) {
		case *agentv1.OpenShellRequest_Data:
			if len(msg.Data) > shellMaxInput {
				return errShellRequest
			}
			if _, err := tty.Write(msg.Data); err != nil {
				return io.EOF // the shell is gone; its output side reports the exit
			}
		case *agentv1.OpenShellRequest_Resize:
			cols, rows, ok := termSize(msg.Resize.GetCols(), msg.Resize.GetRows())
			if !ok {
				return errShellRequest
			}
			_ = tty.Resize(ctx, cols, rows)
		default:
			return errShellRequest
		}
	}
}

// accountCtr is a hosting account whose container is running.
type accountCtr struct {
	name     string
	uid, gid uint32
}

// runningAccount checks ref against the account's Linux user and that its
// container is running (notRunning if it is not).
func (s *Service) runningAccount(ctx context.Context, ref *agentv1.AccountRef, notRunning error) (accountCtr, error) {
	name, uid, err := s.checkRef(ref)
	if err != nil {
		return accountCtr{}, err
	}
	if s.docker == nil || s.Runtime.Image == "" {
		return accountCtr{}, errRuntimeUnavailable
	}
	if !s.host.isRoot() {
		return accountCtr{}, errNotRoot
	}
	idx, err := s.passwd()
	if err != nil {
		return accountCtr{}, err
	}
	e, ok := idx.byName[LinuxUserPrefix+name]
	if !ok {
		return accountCtr{}, errMissing
	}
	if e.UID != uid {
		return accountCtr{}, errConflict
	}
	st, err := s.docker.inspect(ctx, containerName(name))
	if err != nil {
		return accountCtr{}, dockerFailure(err, "inspect")
	}
	if !st.Exists || st.State != "running" {
		return accountCtr{}, notRunning
	}
	return accountCtr{name: name, uid: uid, gid: e.GID}, nil
}
