package commands

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Cron (PLAN P1-D11). supercronic runs inside each account container and
// reads cron/crontab from the account's runtime directory, mounted
// read-only at /etc/orbio/cron. Each line runs the image's job runner
// with a job id; the runner runs cron/jobs/<id>.sh with bash as the
// account's uid and records the run in the home under .orbio/cron/<id>/.
// supercronic watches the crontab (inotify), so writing it never restarts
// the container.

const (
	maxCronJobs    = 100
	maxCronCommand = 4096
	maxCronSpec    = 128
	// cronRunsKept matches the runner's own pruning (deploy/images/ols/cron-run).
	cronRunsKept = 20
	// cronOutputCap is what a run keeps of its output; the runner writes one
	// byte more so a cut can be told apart from an exact fit.
	cronOutputCap = 64 << 10
	// cronRunsDir is relative to the home.
	cronRunsDir = ".orbio/cron"
	ctrCronDir  = "/etc/orbio/cron"
	cronRunner  = "/usr/local/lib/orbio/cron-run"
)

var errInvalidCron = status.Error(codes.InvalidArgument, "invalid_cron_request")

// cronMacros are the shorthand schedules supercronic understands that also
// mean the same in every other cron; @reboot and @every are left out.
var cronMacros = []string{"@hourly", "@daily", "@midnight", "@weekly", "@monthly", "@yearly", "@annually"}

// cronFields are the bounds of minute, hour, day of month, month and day of
// week (0 is Sunday). Names (JAN, MON) are not accepted here: the API turns
// them into numbers.
var cronFields = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}

// ValidCronSchedule reports whether spec is five space-separated fields of
// numbers, ranges, steps and lists within the field's bounds, or one of
// cronMacros. Only digits, '*', ',', '-', '/' and single spaces get
// through, so a schedule cannot add a line or a command to the crontab.
func ValidCronSchedule(spec string) bool {
	if len(spec) == 0 || len(spec) > maxCronSpec {
		return false
	}
	if slices.Contains(cronMacros, spec) {
		return true
	}
	fields := strings.Split(spec, " ")
	if len(fields) != len(cronFields) {
		return false
	}
	for i, f := range fields {
		if !validCronField(f, cronFields[i][0], cronFields[i][1]) {
			return false
		}
	}
	return true
}

func validCronField(f string, lo, hi int) bool {
	items := strings.Split(f, ",")
	if len(items) > 60 {
		return false
	}
	for _, it := range items {
		rng, step, hasStep := strings.Cut(it, "/")
		if hasStep {
			n, ok := cronNum(step)
			if !ok || n < 1 || n > hi-lo+1 {
				return false
			}
		}
		if rng == "*" {
			continue
		}
		a, b, isRange := strings.Cut(rng, "-")
		x, ok := cronNum(a)
		if !ok || x < lo || x > hi {
			return false
		}
		if !isRange {
			// "5/10" means something different in different crons; refuse it.
			if hasStep {
				return false
			}
			continue
		}
		y, ok := cronNum(b)
		if !ok || y < x || y > hi {
			return false
		}
	}
	return true
}

// cronNum parses 1 or 2 digits.
func cronNum(s string) (int, bool) {
	if len(s) == 0 || len(s) > 2 {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// ValidCronCommand reports whether c is one line of valid UTF-8 without
// control characters (tab allowed), not blank, at most maxCronCommand bytes.
func ValidCronCommand(c string) bool {
	if len(c) > maxCronCommand || strings.TrimSpace(c) == "" || !utf8.ValidString(c) {
		return false
	}
	for _, r := range c {
		if (r < 0x20 && r != '\t') || r == 0x7f || r == ' ' || r == ' ' {
			return false
		}
	}
	return true
}

type cronJob struct{ ID, Schedule, Command string }

func checkCronJobs(in []*agentv1.CronJob) ([]cronJob, error) {
	if len(in) > maxCronJobs {
		return nil, errInvalidCron
	}
	seen := map[string]bool{}
	out := make([]cronJob, 0, len(in))
	for _, j := range in {
		if !uuidRe.MatchString(j.GetId()) || seen[j.GetId()] ||
			!ValidCronSchedule(j.GetSchedule()) || !ValidCronCommand(j.GetCommand()) {
			return nil, errInvalidCron
		}
		seen[j.GetId()] = true
		out = append(out, cronJob{ID: j.GetId(), Schedule: j.GetSchedule(), Command: j.GetCommand()})
	}
	sort.Slice(out, func(i, k int) bool { return out[i].ID < out[k].ID })
	return out, nil
}

// cronHeader starts every crontab, also the empty one a new runtime gets.
const cronHeader = "# Written by the Orbiopanel agent. Do not edit: changes are overwritten.\n" +
	"# Times are UTC. Each job runs " + cronRunner + " <job id>.\n"

// renderCron returns the crontab and one script per job, keyed by path
// relative to the account's runtime directory.
func renderCron(jobs []cronJob) (scripts map[string][]byte, crontab []byte) {
	scripts = make(map[string][]byte, len(jobs))
	var b strings.Builder
	b.WriteString(cronHeader)
	for _, j := range jobs {
		scripts["cron/jobs/"+j.ID+".sh"] = []byte(j.Command + "\n")
		b.WriteString(j.Schedule + " " + cronRunner + " " + j.ID + "\n")
	}
	return scripts, []byte(b.String())
}

// WriteCrontab replaces the account's cron jobs.
func (s *Service) WriteCrontab(_ context.Context, req *agentv1.WriteCrontabRequest) (*agentv1.WriteCrontabResponse, error) {
	name, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if s.Runtime.Root == "" {
		return nil, errRuntimeUnavailable
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	jobs, err := checkCronJobs(req.GetJobs())
	if err != nil {
		return nil, err
	}
	idx, err := s.passwd()
	if err != nil {
		return nil, err
	}
	e, ok := idx.byName[LinuxUserPrefix+name]
	if !ok {
		return nil, errMissing
	}
	if e.UID != uid {
		return nil, errConflict
	}
	scripts, crontab := renderCron(jobs)
	changed, err := s.host.writeCron(s.Runtime.Root, name, e.GID, scripts, crontab)
	if err != nil {
		if errors.Is(err, errRootUnsafe) {
			return nil, errRootUnsafe
		}
		return nil, status.Error(codes.Internal, "write crontab")
	}
	return &agentv1.WriteCrontabResponse{Changed: changed}, nil
}

var cronRunName = regexp.MustCompile(`^([0-9]{19})\.(meta|out)$`)

// maxCronDirEntries bounds how much of a run directory is looked at; the
// runner keeps about 40 entries.
const maxCronDirEntries = 1000

// CronRunResults reads one job's recorded runs from the home.
func (s *Service) CronRunResults(ctx context.Context, req *agentv1.CronRunResultsRequest) (*agentv1.CronRunResultsResponse, error) {
	id := req.GetJobId()
	if !uuidRe.MatchString(id) || req.GetSinceUnixNano() < 0 {
		return nil, errInvalidCron
	}
	since := req.GetSinceUnixNano()
	out := &agentv1.CronRunResultsResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		dir := cronRunsDir + "/" + id
		fi, err := r.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return nil
		}
		d, err := openRead(r, dir)
		if err != nil {
			return err
		}
		names, err := d.Readdirnames(maxCronDirEntries)
		_ = d.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		type entry struct{ meta, out bool }
		runs := map[int64]*entry{}
		for _, n := range names {
			m := cronRunName.FindStringSubmatch(n)
			if m == nil {
				continue
			}
			start, err := strconv.ParseInt(m[1], 10, 64)
			if err != nil || start < since {
				continue
			}
			e := runs[start]
			if e == nil {
				e = &entry{}
				runs[start] = e
			}
			if m[2] == "meta" {
				e.meta = true
			} else {
				e.out = true
			}
		}
		starts := make([]int64, 0, len(runs))
		for k := range runs {
			starts = append(starts, k)
		}
		slices.Sort(starts)
		// The newest few beyond what the runner keeps, in case it has not
		// pruned yet.
		if len(starts) > cronRunsKept+5 {
			starts = starts[len(starts)-cronRunsKept-5:]
		}
		for _, start := range starts {
			e := runs[start]
			base := dir + "/" + strconv.FormatInt(start, 10)
			run := &agentv1.CronRun{StartedUnixNano: start}
			if e.meta {
				if b, _, err := readSmall(r, base+".meta", 128); err == nil {
					if end, code, ok := parseCronMeta(b, start); ok {
						run.FinishedUnixNano, run.ExitCode = end, code
					}
				}
			}
			if e.out {
				if b, cut, err := readSmall(r, base+".out", cronOutputCap); err == nil {
					run.Output, run.OutputTruncated = b, cut
				}
			}
			out.Runs = append(out.Runs, run)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// parseCronMeta reads the runner's "<start ns> <end ns> <exit code>" line.
// The record is customer data, so anything odd is ignored.
func parseCronMeta(b []byte, start int64) (end int64, code int32, ok bool) {
	f := strings.Fields(string(b))
	if len(f) != 3 || f[0] != strconv.FormatInt(start, 10) {
		return 0, 0, false
	}
	end, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}
	c, err := strconv.ParseInt(f[2], 10, 32)
	if err != nil || c < 0 || c > 255 {
		return 0, 0, false
	}
	return end, int32(c), true
}

// readSmall reads at most limit bytes of a regular file (never a FIFO or a
// device, which could block or never end) and reports whether there was
// more.
func readSmall(r *os.Root, rel string, limit int) ([]byte, bool, error) {
	fi, err := r.Lstat(rel)
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, errNotFile
	}
	f, err := openRead(r, rel)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, false, errNotFile
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	if len(b) > limit {
		return b[:limit], true, nil
	}
	return b, false, nil
}
