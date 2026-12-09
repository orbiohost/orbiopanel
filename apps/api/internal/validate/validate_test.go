package validate

import (
	"strings"
	"testing"
)

func TestEmail(t *testing.T) {
	good := map[string]string{
		"Admin@Example.com":      "admin@example.com",
		" a.b+tag@sub.ex.co.in ": "a.b+tag@sub.ex.co.in", //nolint:gocritic // the spaces are what is being tested
		"x@xn--80ak6aa92e.com":   "x@xn--80ak6aa92e.com",
	}
	for in, want := range good {
		if got, err := Email(in); err != nil || got != want {
			t.Errorf("Email(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "a", "a@", "@b.com", "a@b", "a@@b.com", "a b@c.com", "\"a\"@b.com", "a@b..com",
		"Name <a@b.com>", "a@-b.com", "a@b.com\r\nBcc: x@y.com", "a..b@c.com", ".a@b.com",
		"a@1.2.3.4", strings.Repeat("a", 65) + "@b.com", "a@" + strings.Repeat("b", 250) + ".com", "ü@b.com",
	}
	for _, in := range bad {
		if got, err := Email(in); err == nil {
			t.Errorf("Email(%q) accepted as %q", in, got)
		}
	}
}

func TestDomain(t *testing.T) {
	for _, in := range []string{"example.com", "a.b.c.example.co.uk", "EXAMPLE.com.", "x1.io"} {
		if _, err := Domain(in); err != nil {
			t.Errorf("Domain(%q): %v", in, err)
		}
	}
	for _, in := range []string{"localhost", "*.example.com", "ex_ample.com", "-a.com", "a-.com", "a..com",
		"example.com/x", "exa mple.com", "1.2.3.4", "a.com;rm -rf /", strings.Repeat("a", 64) + ".com", "$(id).com"} {
		if _, err := Domain(in); err == nil {
			t.Errorf("Domain(%q) accepted", in)
		}
	}
}

func TestLinuxUsername(t *testing.T) {
	for _, in := range []string{"alice", "site_1", "abc"} {
		if _, err := LinuxUsername(in); err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
	for _, in := range []string{"root", "ab", "1abc", "Alice", "a-b", "orbio-api", "orbiox", "a b", "systemd_x", strings.Repeat("a", 33), "../x"} {
		if _, err := LinuxUsername(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestDisplayName(t *testing.T) {
	if got, err := DisplayName("  प्रिया Sharma "); err != nil || got != "प्रिया Sharma" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, in := range []string{"", "   ", "a\nb", "evil\u202Egnp.exe", strings.Repeat("x", 101), "\x00"} {
		if _, err := DisplayName(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func FuzzEmail(f *testing.F) {
	for _, s := range []string{"a@b.com", "x\r\n@y.com", "a@b", "\"q\"@x.io"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Email(s)
		if err != nil {
			return
		}
		if strings.ContainsAny(got, "\r\n\x00 <>\"(),;:[]\\") || strings.Count(got, "@") != 1 || got != strings.ToLower(got) {
			t.Fatalf("Email(%q) accepted unsafe %q", s, got)
		}
		if again, err := Email(got); err != nil || again != got {
			t.Fatalf("not idempotent: %q -> %q (%v)", got, again, err)
		}
	})
}

func FuzzDomain(f *testing.F) {
	for _, s := range []string{"example.com", "a..b", "*.x.com", "x.123"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Domain(s)
		if err != nil {
			return
		}
		for _, c := range got {
			if c != '.' && c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				t.Fatalf("Domain(%q) accepted char %q", s, c)
			}
		}
		if strings.HasPrefix(got, "-") || strings.Contains(got, "..") || strings.HasPrefix(got, ".") {
			t.Fatalf("Domain(%q) accepted %q", s, got)
		}
	})
}
