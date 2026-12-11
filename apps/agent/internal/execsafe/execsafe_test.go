package execsafe

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRejectsBinaryNotInAllowList(t *testing.T) {
	for _, b := range []Binary{"/bin/sh", "sh", "/usr/sbin/useradd ", "../usr/sbin/useradd", ""} {
		if _, err := Run(context.Background(), b, nil, Options{}); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%q: err = %v, want ErrNotAllowed", b, err)
		}
	}
}

func TestRejectsBadArguments(t *testing.T) {
	cases := [][]string{
		{"a\x00b"},
		{strings.Repeat("x", maxArgLen+1)},
		make([]string, maxArgs+1),
	}
	for i, args := range cases {
		if _, err := Run(context.Background(), UserAdd, args, Options{}); !errors.Is(err, ErrBadArg) {
			t.Errorf("case %d: err = %v, want ErrBadArg", i, err)
		}
	}
}

// allowForTest temporarily adds a harmless binary to the allow-list.
func allowForTest(t *testing.T, b Binary) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux binaries")
	}
	if _, err := os.Stat(string(b)); err != nil {
		t.Skipf("%s not present", b)
	}
	allowed[b] = true
	t.Cleanup(func() { delete(allowed, b) })
}

func TestRunsWithFixedEnvironmentAndNoShell(t *testing.T) {
	const envBin Binary = "/usr/bin/env"
	allowForTest(t, envBin)
	t.Setenv("ORBIO_SECRET_SHOULD_NOT_LEAK", "x")
	res, err := Run(context.Background(), envBin, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(res.Stdout))
	if strings.Join(got, " ") != strings.Join(env, " ") {
		t.Fatalf("child environment = %v, want exactly %v", got, env)
	}
}

func TestArgumentsAreNotInterpreted(t *testing.T) {
	const echo Binary = "/usr/bin/echo"
	allowForTest(t, echo)
	arg := "$(id); `id` | id > /tmp/x"
	res, err := Run(context.Background(), echo, []string{arg}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(res.Stdout)) != arg {
		t.Fatalf("stdout = %q, want the argument verbatim", res.Stdout)
	}
}

func TestOutputIsCapped(t *testing.T) {
	const yes Binary = "/usr/bin/head"
	allowForTest(t, yes)
	res, err := Run(context.Background(), yes, []string{"-c", "100000", "/dev/zero"}, Options{MaxOutput: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stdout) != 1000 || !res.Truncated {
		t.Fatalf("kept %d bytes, truncated=%v; want 1000, true", len(res.Stdout), res.Truncated)
	}
}

func TestTimeoutKills(t *testing.T) {
	const sleep Binary = "/usr/bin/sleep"
	allowForTest(t, sleep)
	start := time.Now()
	_, err := Run(context.Background(), sleep, []string{"30"}, Options{Timeout: 200 * time.Millisecond})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v to kill", d)
	}
}

func TestNonZeroExitIsExitError(t *testing.T) {
	const f Binary = "/usr/bin/false"
	allowForTest(t, f)
	res, err := Run(context.Background(), f, nil, Options{})
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 || res.ExitCode != 1 {
		t.Fatalf("err = %v, exit = %d; want ExitError with code 1", err, res.ExitCode)
	}
}

func TestLogSafe(t *testing.T) {
	got := logSafe([]byte("  line1\nline2\x1b[31m\xff  "))
	if strings.ContainsAny(got, "\n\x1b") || !strings.HasPrefix(got, "line1 line2") {
		t.Fatalf("logSafe = %q", got)
	}
	if len(logSafe([]byte(strings.Repeat("é", 400)))) > 300 {
		t.Fatal("logSafe did not cap length")
	}
}

func TestRunStreamChecksOptions(t *testing.T) {
	cases := []Stream{
		{Env: []string{"PATH=/tmp"}},
		{Env: []string{"MYSQL_PWD=short"}},
		{Env: []string{"MYSQL_PWD"}},
		{Env: []string{"LD_PRELOAD=/tmp/x.so"}},
		{UID: 1000},
		{GID: 1000},
	}
	for i, st := range cases {
		if _, err := RunStream(context.Background(), UserAdd, nil, Options{}, st); !errors.Is(err, ErrBadStream) {
			t.Errorf("case %d: err = %v, want ErrBadStream", i, err)
		}
	}
}

func TestRunStreamPipesAndEnv(t *testing.T) {
	const catBin Binary = "/usr/bin/cat"
	allowForTest(t, catBin)
	var out strings.Builder
	if _, err := RunStream(context.Background(), catBin, nil, Options{}, Stream{Stdin: strings.NewReader("hello"), Stdout: &out}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hello" {
		t.Fatalf("stdout = %q", out.String())
	}
	const envBin Binary = "/usr/bin/env"
	allowForTest(t, envBin)
	out.Reset()
	if _, err := RunStream(context.Background(), envBin, nil, Options{}, Stream{Stdout: &out, Env: []string{"MYSQL_PWD=ABCDEFGHIJKLMNOPQRSTUVWXYZ"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "MYSQL_PWD=ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		t.Fatalf("env = %q", out.String())
	}
}
