package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

const (
	jobA = "0193a5f0-0000-7000-8000-0000000000c1"
	jobB = "0193a5f0-0000-7000-8000-0000000000c2"
)

func TestValidCronSchedule(t *testing.T) {
	good := []string{
		"* * * * *", "*/5 * * * *", "0 3 * * *", "15,45 9-17 * * 1-5", "0 0 1 1 *",
		"0-59/15 */2 1-31/3 1-12 0-6", "59 23 31 12 6", "@hourly", "@daily", "@midnight",
		"@weekly", "@monthly", "@yearly", "@annually", "0 0 29 2 *",
	}
	for _, s := range good {
		if !ValidCronSchedule(s) {
			t.Errorf("ValidCronSchedule(%q) = false", s)
		}
	}
	bad := []string{
		"", "* * * *", "* * * * * *", "*  * * * *", " * * * * *", "* * * * * ", "60 * * * *",
		"* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 0 *", "* * * 13 *", "* * * * 7",
		"5-2 * * * *", "*/0 * * * *", "*/61 * * * *", "5/10 * * * *", "1- * * * *", "-1 * * * *",
		"a * * * *", "* * * JAN *", "* * * * MON", "@reboot", "@every 1m", "@HOURLY", "? * * * *",
		"L * * * *", "1#2 * * * *", "* * * * *\n* * * * * id", "*\t* * * *", "007 * * * *",
		"1,,2 * * * *", ", * * * *", "*/5/5 * * * *", "* * * * * echo",
		strings.Repeat("1,", 61) + "1 * * * *",
	}
	for _, s := range bad {
		if ValidCronSchedule(s) {
			t.Errorf("ValidCronSchedule(%q) = true", s)
		}
	}
}

func TestValidCronCommand(t *testing.T) {
	for _, c := range []string{"php /home/site/wp-cron.php", "wp cron event run --due-now", "echo 'a\tb' > /dev/null", "echo ünï"} {
		if !ValidCronCommand(c) {
			t.Errorf("ValidCronCommand(%q) = false", c)
		}
	}
	for _, c := range []string{"", "   ", "echo a\necho b", "echo a\r", "echo \x00", "echo \x1b[2J", "echo \x7f", "echo \u2028",
		"echo \xff", strings.Repeat("a", maxCronCommand+1)} {
		if ValidCronCommand(c) {
			t.Errorf("ValidCronCommand(%q) = true", c)
		}
	}
}

// FuzzCronSchedule: whatever gets through can only hold the characters of
// numbers, ranges, steps and lists, so it can never add a crontab line, an
// environment setting or a command.
func FuzzCronSchedule(f *testing.F) {
	for _, s := range []string{"* * * * *", "*/5 1-3 * * 0", "@daily", "0 0 1 1 *\n* * * * * x", "1-2/3,4 * * * *"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !ValidCronSchedule(s) {
			return
		}
		if strings.HasPrefix(s, "@") {
			if strings.ContainsAny(s, " \t\n\r=") {
				t.Fatalf("macro with separators accepted: %q", s)
			}
			return
		}
		if strings.Trim(s, "0123456789*,-/ ") != "" || strings.Count(s, " ") != 4 {
			t.Fatalf("accepted %q", s)
		}
	})
}

func cronReq(jobs ...*agentv1.CronJob) *agentv1.WriteCrontabRequest {
	return &agentv1.WriteCrontabRequest{Meta: meta(), Account: ref("shop", 20010), Jobs: jobs}
}

func TestWriteCrontab(t *testing.T) {
	s, h, _ := newRuntimeService(t)
	ctx := context.Background()
	r, err := s.WriteCrontab(ctx, cronReq(
		&agentv1.CronJob{Id: jobB, Schedule: "*/5 * * * *", Command: "wp cron event run --due-now"},
		&agentv1.CronJob{Id: jobA, Schedule: "@daily", Command: "echo 'it''s $HOME' ; rm -rf ~/tmp/x"},
	))
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetChanged() {
		t.Error("first write reported no change")
	}
	got := h.cron["shop"]
	want := cronHeader +
		"@daily /usr/local/lib/orbio/cron-run " + jobA + "\n" +
		"*/5 * * * * /usr/local/lib/orbio/cron-run " + jobB + "\n"
	if string(got["cron/crontab"]) != want {
		t.Errorf("crontab =\n%s\nwant\n%s", got["cron/crontab"], want)
	}
	// The command only ever reaches a script file, never the crontab line.
	if string(got["cron/jobs/"+jobA+".sh"]) != "echo 'it''s $HOME' ; rm -rf ~/tmp/x\n" {
		t.Errorf("script = %q", got["cron/jobs/"+jobA+".sh"])
	}
	if len(got) != 3 {
		t.Errorf("files = %v", got)
	}

	r, err = s.WriteCrontab(ctx, cronReq(
		&agentv1.CronJob{Id: jobB, Schedule: "*/5 * * * *", Command: "wp cron event run --due-now"},
		&agentv1.CronJob{Id: jobA, Schedule: "@daily", Command: "echo 'it''s $HOME' ; rm -rf ~/tmp/x"},
	))
	if err != nil || r.GetChanged() {
		t.Errorf("same jobs again: changed=%v err=%v", r.GetChanged(), err)
	}

	// An empty list leaves only the header.
	if _, err := s.WriteCrontab(ctx, cronReq()); err != nil {
		t.Fatal(err)
	}
	if got := h.cron["shop"]; len(got) != 1 || string(got["cron/crontab"]) != cronHeader {
		t.Errorf("after clearing: %v", got)
	}
}

func TestWriteCrontabRefuses(t *testing.T) {
	s, h, _ := newRuntimeService(t)
	ctx := context.Background()
	ok := &agentv1.CronJob{Id: jobA, Schedule: "* * * * *", Command: "true"}
	cases := map[string]*agentv1.WriteCrontabRequest{
		"bad id":           cronReq(&agentv1.CronJob{Id: "../x", Schedule: "* * * * *", Command: "true"}),
		"duplicate id":     cronReq(ok, ok),
		"bad schedule":     cronReq(&agentv1.CronJob{Id: jobA, Schedule: "* * * * * *", Command: "true"}),
		"newline schedule": cronReq(&agentv1.CronJob{Id: jobA, Schedule: "* * * * *\n* * * * * id", Command: "true"}),
		"newline command":  cronReq(&agentv1.CronJob{Id: jobA, Schedule: "* * * * *", Command: "true\n* * * * * id"}),
		"empty command":    cronReq(&agentv1.CronJob{Id: jobA, Schedule: "* * * * *"}),
		"wrong uid":        {Meta: meta(), Account: ref("shop", 20011), Jobs: []*agentv1.CronJob{ok}},
		"bad account":      {Meta: meta(), Account: ref("../x", 20010)},
	}
	many := cronReq()
	for i := range maxCronJobs + 1 {
		many.Jobs = append(many.Jobs, &agentv1.CronJob{Id: fmt.Sprintf("0193a5f0-0000-7000-8000-%012x", i), Schedule: "* * * * *", Command: "true"})
	}
	cases["too many"] = many
	for name, req := range cases {
		if _, err := s.WriteCrontab(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(h.cron) != 0 {
		t.Errorf("something was written: %v", h.cron)
	}
	h.root = false
	if _, err := s.WriteCrontab(ctx, cronReq(ok)); !errors.Is(err, errNotRoot) {
		t.Errorf("not root: %v", err)
	}
}

func TestEnsureAccountRuntimeKeepsCrontab(t *testing.T) {
	s, h, d := newRuntimeService(t)
	ctx := context.Background()
	if _, err := s.EnsureAccountRuntime(ctx, ensureReq()); err != nil {
		t.Fatal(err)
	}
	if string(h.cron["shop"]["cron/crontab"]) != cronHeader {
		t.Fatalf("new runtime has no empty crontab: %v", h.cron["shop"])
	}
	if _, err := s.WriteCrontab(ctx, cronReq(&agentv1.CronJob{Id: jobA, Schedule: "@hourly", Command: "true"})); err != nil {
		t.Fatal(err)
	}
	created := len(d.calls)
	if _, err := s.EnsureAccountRuntime(ctx, ensureReq()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h.cron["shop"]["cron/crontab"]), jobA) {
		t.Error("EnsureAccountRuntime reset the crontab")
	}
	for _, c := range d.calls[created:] {
		if strings.HasPrefix(c, "create") || strings.HasPrefix(c, "remove") {
			t.Errorf("container recreated after a crontab change: %v", d.calls[created:])
		}
	}
}

func TestCronRunResults(t *testing.T) {
	s, h, _ := newRuntimeService(t)
	h.homeDir = t.TempDir()
	ctx := context.Background()
	req := func(since int64) *agentv1.CronRunResultsRequest {
		return &agentv1.CronRunResultsRequest{Meta: meta(), Account: ref("shop", 20010), JobId: jobA, SinceUnixNano: since}
	}
	// No runs yet: no directory.
	r, err := s.CronRunResults(ctx, req(0))
	if err != nil || len(r.GetRuns()) != 0 {
		t.Fatalf("no runs: %v %v", r, err)
	}

	dir := filepath.Join(h.homeDir, ".orbio", "cron", jobA)
	must(t, os.MkdirAll(dir, 0o700))
	put := func(name, data string) { must(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600)) }
	const t1, t2, t3, t4 = "1765000000000000001", "1765000060000000002", "1765000120000000003", "1765000180000000004"
	put(t1+".meta", t1+" 1765000001000000000 0\n")
	put(t1+".out", "hello\n")
	put(t2+".meta", t2+" 1765000061000000000 3\n")
	put(t2+".out", strings.Repeat("x", cronOutputCap+1))
	put(t3+".out", "still going") // no result yet
	put(t4+".meta", "1 2 3\n")    // does not match its name: ignored
	put("junk.meta", "x")
	must(t, syscall.Mkfifo(filepath.Join(dir, "1765000240000000005.out"), 0o600)) // never opened

	r, err = s.CronRunResults(ctx, req(0))
	if err != nil {
		t.Fatal(err)
	}
	runs := r.GetRuns()
	if len(runs) != 5 {
		t.Fatalf("runs = %v", runs)
	}
	if runs[0].GetExitCode() != 0 || runs[0].GetFinishedUnixNano() != 1765000001000000000 || string(runs[0].GetOutput()) != "hello\n" {
		t.Errorf("run 1 = %v", runs[0])
	}
	if runs[1].GetExitCode() != 3 || !runs[1].GetOutputTruncated() || len(runs[1].GetOutput()) != cronOutputCap {
		t.Errorf("run 2: code %d truncated %v len %d", runs[1].GetExitCode(), runs[1].GetOutputTruncated(), len(runs[1].GetOutput()))
	}
	if runs[2].GetFinishedUnixNano() != 0 || string(runs[2].GetOutput()) != "still going" {
		t.Errorf("run 3 = %v", runs[2])
	}
	if runs[3].GetFinishedUnixNano() != 0 {
		t.Errorf("forged record accepted: %v", runs[3])
	}
	if len(runs[4].GetOutput()) != 0 {
		t.Errorf("FIFO read: %v", runs[4])
	}

	r, err = s.CronRunResults(ctx, req(1765000120000000003))
	if err != nil || len(r.GetRuns()) != 3 || r.GetRuns()[0].GetStartedUnixNano() != 1765000120000000003 {
		t.Errorf("since: %v %v", r, err)
	}
	if _, err := s.CronRunResults(ctx, &agentv1.CronRunResultsRequest{Meta: meta(), Account: ref("shop", 20010), JobId: "../../etc"}); err == nil {
		t.Error("bad job id accepted")
	}
}
