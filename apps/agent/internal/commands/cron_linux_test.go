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

// TestLinuxCron runs real jobs in a real account container: a new crontab
// is picked up without restarting the container, jobs run as the account's
// uid in its home with php available, results and exit codes are recorded,
// and a crontab supercronic cannot read stops cron only, not the website.
// Needs ORBIO_TEST_OLS_IMAGE. Takes about two minutes (cron runs on the
// minute).
func TestLinuxCron(t *testing.T) {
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
	const uid, port = 59976, 39976
	account := ref("zctest", uid)
	_, err = s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: account})
	must(t, err)
	t.Cleanup(func() {
		_, _ = s.RemoveAccountRuntime(context.Background(), &agentv1.RemoveAccountRuntimeRequest{Meta: meta(), Account: account})
		_, _ = s.DeleteAccount(context.Background(), &agentv1.DeleteAccountRequest{Meta: meta(), Account: account})
	})
	_, err = s.EnsureAccountRuntime(ctx, &agentv1.EnsureAccountRuntimeRequest{Meta: meta(), Account: account, HostPort: port, Vhosts: []*agentv1.Vhost{
		{Id: siteA, Domains: []string{"cr.zctest.test"}, DocRoot: "sites/cr/public", PhpVersion: "8.4"},
	}})
	must(t, err)

	inCtr := func(cmd string) string {
		t.Helper()
		r, err := docker.exec(ctx, containerName("zctest"), execSpec{
			User: "59976:59976", MaxStdout: 1 << 16, MaxStderr: 1 << 10, Cmd: []string{"/bin/bash", "-c", cmd},
		})
		must(t, err)
		return string(r.Stdout)
	}
	// /tmp is a tmpfs: the marker disappears if the container restarts.
	inCtr("touch /tmp/zc-marker")
	waitFor := func(what string, d time.Duration, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(d)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(time.Second)
		}
	}
	waitFor("supercronic", 20*time.Second, func() bool {
		return strings.Contains(inCtr(`cat /proc/[0-9]*/comm 2>/dev/null`), "supercronic")
	})

	_, err = s.WriteCrontab(ctx, &agentv1.WriteCrontabRequest{Meta: meta(), Account: account, Jobs: []*agentv1.CronJob{
		{Id: jobA, Schedule: "* * * * *", Command: `echo "U=$(id -u) H=$HOME D=$(pwd)"; php -r 'echo "P=", 6*7, "\n";'`},
		{Id: jobB, Schedule: "* * * * *", Command: `echo failing >&2; exit 3`},
	}})
	must(t, err)

	results := func(id string) []*agentv1.CronRun {
		r, err := s.CronRunResults(ctx, &agentv1.CronRunResultsRequest{Meta: meta(), Account: account, JobId: id})
		must(t, err)
		return r.GetRuns()
	}
	finished := func(id string) *agentv1.CronRun {
		for _, r := range results(id) {
			if r.GetFinishedUnixNano() != 0 {
				return r
			}
		}
		return nil
	}
	waitFor("both jobs to run", 130*time.Second, func() bool { return finished(jobA) != nil && finished(jobB) != nil })

	a := finished(jobA)
	if a.GetExitCode() != 0 {
		t.Errorf("job A exit = %d, output %q", a.GetExitCode(), a.GetOutput())
	}
	for _, want := range []string{"U=59976", "H=/home/site", "D=/home/site", "P=42"} {
		if !strings.Contains(string(a.GetOutput()), want) {
			t.Errorf("job A output lacks %q: %q", want, a.GetOutput())
		}
	}
	b := finished(jobB)
	if b.GetExitCode() != 3 || strings.TrimSpace(string(b.GetOutput())) != "failing" {
		t.Errorf("job B = exit %d, output %q", b.GetExitCode(), b.GetOutput())
	}
	if inCtr("test -e /tmp/zc-marker && echo kept") != "kept\n" {
		t.Error("the container restarted when the crontab changed")
	}
	// Records belong to the account and are private to it.
	fi, err := os.Stat(filepath.Join(acc.Root, "zctest", ".orbio", "cron", jobA))
	must(t, err)
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("run directory mode = %v", fi.Mode().Perm())
	}

	// Removing a job removes its script; the crontab no longer names it.
	_, err = s.WriteCrontab(ctx, &agentv1.WriteCrontabRequest{Meta: meta(), Account: account, Jobs: []*agentv1.CronJob{
		{Id: jobA, Schedule: "0 0 1 1 *", Command: "true"},
	}})
	must(t, err)
	if _, err := os.Stat(filepath.Join(rt.Root, "zctest", "cron", "jobs", jobB+".sh")); !os.IsNotExist(err) {
		t.Errorf("job B's script is still there: %v", err)
	}
	if got := inCtr("cat /etc/orbio/cron/crontab"); strings.Contains(got, jobB) || !strings.Contains(got, "0 0 1 1 * ") {
		t.Errorf("crontab in the container:\n%s", got)
	}

	// A crontab supercronic cannot read stops cron only; the web server stays.
	must(t, os.WriteFile(filepath.Join(rt.Root, "zctest", "cron", "crontab"), []byte("not a crontab\n"), 0o640))
	waitFor("supercronic to refuse the crontab", 20*time.Second, func() bool {
		return !strings.Contains(inCtr(`cat /proc/[0-9]*/comm 2>/dev/null`), "supercronic")
	})
	if inCtr("test -e /tmp/zc-marker && echo kept") != "kept\n" {
		t.Fatal("a bad crontab restarted the container")
	}
	// The agent's next write repairs it, and cron comes back within 10 s.
	_, err = s.WriteCrontab(ctx, &agentv1.WriteCrontabRequest{Meta: meta(), Account: account})
	must(t, err)
	waitFor("supercronic to come back", 20*time.Second, func() bool {
		return strings.Contains(inCtr(`cat /proc/[0-9]*/comm 2>/dev/null`), "supercronic")
	})
}
