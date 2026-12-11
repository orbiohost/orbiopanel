package validate

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Cron errors.
var (
	ErrCronSchedule  = errors.New("invalid_cron_schedule")
	ErrCronNeverRuns = errors.New("cron_schedule_never_runs")
	ErrCronCommand   = errors.New("invalid_cron_command")
)

// MaxCronCommand is the longest command a job may have (the agent's limit).
const MaxCronCommand = 4096

// cronMacros map the shorthand schedules to their five fields. @reboot and
// @every are not offered: they mean different things in different crons.
var cronMacros = map[string]string{
	"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@weekly": "0 0 * * 0",
	"@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
}

type cronField struct {
	lo, hi int
	names  []string // names[i] is value lo+i
}

var cronFieldDefs = [5]cronField{
	{lo: 0, hi: 59},
	{lo: 0, hi: 23},
	{lo: 1, hi: 31},
	{lo: 1, hi: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	{lo: 0, hi: 6, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// CronSpec is a parsed schedule: which minutes, hours, days, months and
// weekdays match, all in UTC.
type CronSpec struct {
	min    [60]bool
	hour   [24]bool
	dom    [32]bool
	month  [13]bool
	dow    [7]bool
	domAll bool
	dowAll bool
}

// CronSchedule checks a schedule as a person typed it and returns it in the
// form the agent accepts: five fields separated by single spaces, numbers
// only (month and weekday names become numbers, "5/15" becomes "5-59/15"),
// or a lower-case @macro. A schedule that can never fire (30 February) is
// refused with ErrCronNeverRuns.
func CronSchedule(in string) (string, *CronSpec, error) {
	s := strings.Join(strings.Fields(in), " ")
	if s == "" || len(s) > 128 || !utf8.ValidString(s) {
		return "", nil, ErrCronSchedule
	}
	if strings.HasPrefix(s, "@") {
		m := strings.ToLower(s)
		f, ok := cronMacros[m]
		if !ok {
			return "", nil, ErrCronSchedule
		}
		spec, _, err := parseCron(f)
		return m, spec, err
	}
	spec, norm, err := parseCron(s)
	if err != nil {
		return "", nil, err
	}
	if len(norm) > 128 {
		return "", nil, ErrCronSchedule
	}
	if len(spec.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), 1)) == 0 {
		return "", nil, ErrCronNeverRuns
	}
	return norm, spec, nil
}

// ParseCronSchedule parses a stored (normalised) schedule.
func ParseCronSchedule(s string) (*CronSpec, error) {
	_, spec, err := CronSchedule(s)
	return spec, err
}

func parseCron(s string) (*CronSpec, string, error) {
	fields := strings.Split(s, " ")
	if len(fields) != 5 {
		return nil, "", ErrCronSchedule
	}
	spec := &CronSpec{}
	sets := [5][]bool{spec.min[:], spec.hour[:], spec.dom[:], spec.month[:], spec.dow[:]}
	norm := make([]string, 5)
	for i, f := range fields {
		n, err := parseCronField(strings.ToLower(f), cronFieldDefs[i], sets[i])
		if err != nil {
			return nil, "", err
		}
		norm[i] = n
	}
	spec.domAll = allSet(spec.dom[1:])
	spec.dowAll = allSet(spec.dow[:])
	return spec, strings.Join(norm, " "), nil
}

func allSet(b []bool) bool {
	for _, v := range b {
		if !v {
			return false
		}
	}
	return true
}

func parseCronField(f string, d cronField, set []bool) (string, error) {
	items := strings.Split(f, ",")
	if len(items) > 60 {
		return "", ErrCronSchedule
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		rng, stepS, hasStep := strings.Cut(it, "/")
		step := 1
		if hasStep {
			n, ok := cronNum(stepS)
			if !ok || n < 1 || n > d.hi-d.lo+1 {
				return "", ErrCronSchedule
			}
			step = n
		}
		var a, b int
		var norm string
		if rng == "*" {
			a, b, norm = d.lo, d.hi, "*"
		} else {
			x, y, isRange := strings.Cut(rng, "-")
			var ok bool
			if a, ok = cronValue(x, d); !ok {
				return "", ErrCronSchedule
			}
			b = a
			switch {
			case isRange:
				if b, ok = cronValue(y, d); !ok || b < a {
					return "", ErrCronSchedule
				}
				norm = strconv.Itoa(a) + "-" + strconv.Itoa(b)
			case hasStep:
				// "5/15": from 5 to the end, as in Vixie cron.
				b = d.hi
				norm = strconv.Itoa(a) + "-" + strconv.Itoa(b)
			default:
				norm = strconv.Itoa(a)
			}
		}
		if hasStep {
			norm += "/" + strconv.Itoa(step)
		}
		for v := a; v <= b; v += step {
			set[v] = true
		}
		out = append(out, norm)
	}
	return strings.Join(out, ","), nil
}

// cronValue parses a number in the field's bounds or one of its names.
func cronValue(s string, d cronField) (int, bool) {
	for i, n := range d.names {
		if s == n {
			return d.lo + i, true
		}
	}
	v, ok := cronNum(s)
	return v, ok && v >= d.lo && v <= d.hi
}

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

// dayMatches applies cron's day rule: when both day of month and day of
// week are restricted, a day matching either one runs the job.
func (c *CronSpec) dayMatches(t time.Time) bool {
	dom, dow := c.dom[t.Day()], c.dow[int(t.Weekday())]
	switch {
	case c.domAll && c.dowAll:
		return true
	case c.domAll:
		return dow
	case c.dowAll:
		return dom
	}
	return dom || dow
}

// Next returns up to n times after t (UTC, whole minutes) when the job
// runs, looking at most five years ahead.
func (c *CronSpec) Next(t time.Time, n int) []time.Time {
	var out []time.Time
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	end := t.AddDate(5, 0, 0)
	for len(out) < n && t.Before(end) {
		switch {
		case !c.month[int(t.Month())]:
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !c.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case !c.hour[t.Hour()]:
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
		case !c.min[t.Minute()]:
			t = t.Add(time.Minute)
		default:
			out = append(out, t)
			t = t.Add(time.Minute)
		}
	}
	return out
}

// CronCommand checks a job's command: one line of text without control
// characters (tabs allowed), not blank, at most MaxCronCommand bytes. The
// command itself is the customer's: it runs as their user in their
// container, like anything they type in the terminal.
func CronCommand(c string) (string, error) {
	c = strings.TrimSpace(c)
	if c == "" || len(c) > MaxCronCommand || !utf8.ValidString(c) {
		return "", ErrCronCommand
	}
	for _, r := range c {
		if (r < 0x20 && r != '\t') || r == 0x7f || r == ' ' || r == ' ' || isBidiControl(r) {
			return "", ErrCronCommand
		}
	}
	return c, nil
}
