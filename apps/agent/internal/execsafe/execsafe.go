// Package execsafe is the only place in Orbiopanel that starts processes.
//
// Rules, all enforced here:
//   - Only binaries in a fixed allow-list of absolute paths can run.
//   - Arguments are an array; nothing is ever passed through a shell.
//   - The environment is replaced by a minimal fixed one.
//   - Stdin is empty; stdout and stderr are capped.
//   - Every run has a timeout, after which the process is killed.
//
// Callers validate any user-derived value before it becomes an argument and
// put "--" before positional arguments, so a value can never be read as an option.
// A Semgrep rule fails CI on any process start outside this package.
package execsafe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Binary is an allow-listed executable. Only the constants below are valid.
type Binary string

// The complete allow-list. Adding a binary needs a SECURITY.md entry.
const (
	UserAdd Binary = "/usr/sbin/useradd"
	UserDel Binary = "/usr/sbin/userdel"
	UserMod Binary = "/usr/sbin/usermod"
)

var allowed = map[Binary]bool{
	UserAdd: true,
	UserDel: true,
	UserMod: true,
}

// Limits.
const (
	DefaultTimeout = 30 * time.Second
	MaxTimeout     = 10 * time.Minute
	DefaultOutput  = 64 << 10
	maxArgs        = 64
	maxArgLen      = 4096
)

// env is the whole environment a child process gets.
var env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}

// Errors.
var (
	ErrNotAllowed = errors.New("execsafe: binary not allowed")
	ErrBadArg     = errors.New("execsafe: invalid argument")
	ErrTimeout    = errors.New("execsafe: timed out")
)

// Options tunes one run. Zero values mean the defaults.
type Options struct {
	Timeout   time.Duration
	MaxOutput int // bytes kept from each of stdout and stderr
}

// Result is what a finished process produced.
type Result struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Truncated bool
}

// ExitError reports a non-zero exit. Stderr is trimmed and capped for logs.
type ExitError struct {
	Binary Binary
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s exited with status %d: %s", e.Binary, e.Code, e.Stderr)
}

// Run executes bin with args and waits for it. A non-zero exit returns the
// Result and an *ExitError.
func Run(ctx context.Context, bin Binary, args []string, opt Options) (Result, error) {
	if !allowed[bin] {
		return Result{}, ErrNotAllowed
	}
	if err := checkArgs(args); err != nil {
		return Result{}, err
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	timeout = min(timeout, MaxTimeout)
	maxOut := opt.MaxOutput
	if maxOut <= 0 {
		maxOut = DefaultOutput
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, string(bin), args...) //nolint:gosec // G204: bin is allow-listed and args is an array; the only process start in the code base
	cmd.Env = env
	cmd.Dir = "/"
	cmd.Stdin = nil
	stdout := &capped{max: maxOut}
	stderr := &capped{max: maxOut}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	setProcAttrs(cmd)

	err := cmd.Run()
	res := Result{
		Stdout: stdout.buf.Bytes(), Stderr: stderr.buf.Bytes(),
		Truncated: stdout.cut || stderr.cut, ExitCode: -1,
	}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() == context.DeadlineExceeded {
		return res, ErrTimeout
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return res, &ExitError{Binary: bin, Code: res.ExitCode, Stderr: logSafe(res.Stderr)}
	}
	return res, err
}

func checkArgs(args []string) error {
	if len(args) > maxArgs {
		return ErrBadArg
	}
	for _, a := range args {
		if len(a) > maxArgLen || strings.ContainsRune(a, 0) {
			return ErrBadArg
		}
	}
	return nil
}

// logSafe trims output to one printable line of at most 300 bytes.
func logSafe(b []byte) string {
	s := strings.TrimSpace(strings.ToValidUTF8(string(b), "?"))
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > 300 {
		s = s[:300]
	}
	return strings.ToValidUTF8(s, "")
}

// capped keeps the first max bytes written and discards the rest.
type capped struct {
	buf bytes.Buffer
	max int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := c.max - c.buf.Len()
	if room <= 0 {
		c.cut = c.cut || len(p) > 0
		return len(p), nil
	}
	if len(p) > room {
		c.buf.Write(p[:room])
		c.cut = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}
