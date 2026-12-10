package validate

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCronSchedule(t *testing.T) {
	good := map[string]string{
		"* * * * *":                "* * * * *",
		"  */5   *  * * * ":        "*/5 * * * *",
		"0 3 * * *":                "0 3 * * *",
		"15,45 9-17 * * mon-fri":   "15,45 9-17 * * 1-5",
		"0 0 1 JAN,Jul *":          "0 0 1 1,7 *",
		"5/15 * * * *":             "5-59/15 * * * *",
		"0 0 * * SUN":              "0 0 * * 0",
		"@Daily":                   "@daily",
		"@hourly":                  "@hourly",
		"@annually":                "@annually",
		"0 0 29 2 *":               "0 0 29 2 *",
		"0-59/15 */2 1-31/3 * 0-6": "0-59/15 */2 1-31/3 * 0-6",
	}
	for in, want := range good {
		got, spec, err := CronSchedule(in)
		if err != nil || got != want || spec == nil {
			t.Errorf("CronSchedule(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *",
		"* * * * 7", "5-2 * * * *", "*/0 * * * *", "@reboot", "@every 5m", "? * * * *", "L * * * *",
		"* * * * *\n* * * * * id", "1#2 * * * *", "* * * janu *", "007 * * * *", "1,,2 * * * *",
		"*/5/5 * * * *", "-1 * * * *", "* * * * mon-sun",
	}
	for _, in := range bad {
		if _, _, err := CronSchedule(in); !errors.Is(err, ErrCronSchedule) {
			t.Errorf("CronSchedule(%q) err = %v, want invalid", in, err)
		}
	}
	for _, in := range []string{"0 0 30 2 *", "0 0 31 4,6,9,11 *", "0 0 31 feb *"} {
		if _, _, err := CronSchedule(in); !errors.Is(err, ErrCronNeverRuns) {
			t.Errorf("CronSchedule(%q) err = %v, want never runs", in, err)
		}
	}
}

func TestCronNext(t *testing.T) {
	from := time.Date(2026, 12, 10, 4, 17, 30, 0, time.UTC) // a Thursday
	cases := []struct {
		spec string
		want []string
	}{
		{"*/15 * * * *", []string{"2026-12-10T04:30", "2026-12-10T04:45", "2026-12-10T05:00"}},
		{"0 3 * * *", []string{"2026-12-11T03:00", "2026-12-12T03:00", "2026-12-13T03:00"}},
		{"30 9 * * mon", []string{"2026-12-14T09:30", "2026-12-21T09:30", "2026-12-28T09:30"}},
		{"@monthly", []string{"2027-01-01T00:00", "2027-02-01T00:00", "2027-03-01T00:00"}},
		// Both day fields restricted: either one matches (the 13th, or a Friday).
		{"0 0 13 * fri", []string{"2026-12-11T00:00", "2026-12-13T00:00", "2026-12-18T00:00"}},
		{"0 0 29 2 *", []string{"2028-02-29T00:00", ""}},
	}
	for _, c := range cases {
		_, spec, err := CronSchedule(c.spec)
		if err != nil {
			t.Fatalf("%s: %v", c.spec, err)
		}
		got := spec.Next(from, 3)
		var s []string
		for _, g := range got {
			s = append(s, g.Format("2006-01-02T15:04"))
		}
		want := c.want
		if want[len(want)-1] == "" {
			want = want[:len(want)-1]
		}
		if strings.Join(s, " ") != strings.Join(want, " ") {
			t.Errorf("%s: next = %v, want %v", c.spec, s, want)
		}
	}
}

func TestCronCommand(t *testing.T) {
	if c, err := CronCommand("  php ~/wp-cron.php  "); err != nil || c != "php ~/wp-cron.php" {
		t.Errorf("trim: %q %v", c, err)
	}
	for _, c := range []string{"", " ", "a\nb", "a\rb", "a\x00", "a\x1b[2J", "a\u202eb", "a\u2028b", "\xff", strings.Repeat("x", MaxCronCommand+1)} {
		if _, err := CronCommand(c); err == nil {
			t.Errorf("CronCommand(%q) accepted", c)
		}
	}
}

// FuzzCronSchedule: an accepted schedule normalises to something that
// parses to itself, holds only the characters the agent allows, and has a
// next run that Next finds without hanging.
func FuzzCronSchedule(f *testing.F) {
	for _, s := range []string{"* * * * *", "*/5 9-17 * jan-mar mon-fri", "@weekly", "5/15 0 1,15 * *", "0 0 31 2 *"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		norm, spec, err := CronSchedule(in)
		if err != nil {
			return
		}
		again, _, err := CronSchedule(norm)
		if err != nil || again != norm {
			t.Fatalf("%q -> %q -> %q, %v", in, norm, again, err)
		}
		if !strings.HasPrefix(norm, "@") && (strings.Trim(norm, "0123456789*,-/ ") != "" || strings.Count(norm, " ") != 4) {
			t.Fatalf("normalised %q has other characters", norm)
		}
		if len(spec.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 2)) == 0 {
			t.Fatalf("%q accepted but never runs", norm)
		}
	})
}
