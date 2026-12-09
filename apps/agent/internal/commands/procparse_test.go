package commands

import "testing"

func TestParseUptime(t *testing.T) {
	cases := []struct {
		in      string
		want    uint64
		wantErr bool
	}{
		{"350735.47 234388.90\n", 350735, false},
		{"0.00 0.00", 0, false},
		{"", 0, true},
		{"abc def", 0, true},
		{"-5 1", 0, true},
		{"NaN 1", 0, true},
		{"+Inf 1", 0, true},
	}
	for _, c := range cases {
		got, err := ParseUptime([]byte(c.in))
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("ParseUptime(%q) = %d, %v; want %d, err=%v", c.in, got, err, c.want, c.wantErr)
		}
	}
}

func TestParseLoadavg(t *testing.T) {
	l1, l5, l15, err := ParseLoadavg([]byte("0.52 0.58 0.59 1/389 12345\n"))
	if err != nil || l1 != 0.52 || l5 != 0.58 || l15 != 0.59 {
		t.Fatalf("got %v %v %v %v", l1, l5, l15, err)
	}
	if _, _, _, err := ParseLoadavg([]byte("0.5 x 1")); err == nil {
		t.Fatal("expected error")
	}
	if _, _, _, err := ParseLoadavg([]byte("0.5")); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseMeminfo(t *testing.T) {
	in := "MemTotal:       16314472 kB\nMemFree:         1234 kB\nMemAvailable:   8000000 kB\nweird line\n"
	total, avail, err := ParseMeminfo([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if total != 16314472*1024 || avail != 8000000*1024 {
		t.Fatalf("got %d %d", total, avail)
	}
	if _, _, err := ParseMeminfo([]byte("MemTotal: 5 kB\n")); err == nil {
		t.Fatal("expected error when MemAvailable missing")
	}
	if _, _, err := ParseMeminfo([]byte("MemTotal: 18446744073709551615 kB\nMemAvailable: 1 kB\n")); err == nil {
		t.Fatal("expected overflow error")
	}
}

func TestParseOSRelease(t *testing.T) {
	in := "NAME=\"Ubuntu\"\nPRETTY_NAME=\"Ubuntu 24.04.3 LTS\"\nID=ubuntu\n"
	if got := ParseOSReleasePrettyName([]byte(in)); got != "Ubuntu 24.04.3 LTS" {
		t.Fatalf("got %q", got)
	}
	if got := ParseOSReleasePrettyName([]byte("PRETTY_NAME='A\x1b[31mB'")); got != "A[31mB" {
		t.Fatalf("control chars not stripped: %q", got)
	}
	if got := ParseOSReleasePrettyName([]byte("ID=x")); got != "" {
		t.Fatalf("got %q", got)
	}
}

func FuzzParsers(f *testing.F) {
	f.Add([]byte("MemTotal: 1 kB\nMemAvailable: 1 kB\n"))
	f.Add([]byte("1.0 2.0 3.0 1/2 3"))
	f.Add([]byte("PRETTY_NAME=\"x\""))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = ParseUptime(b)
		_, _, _, _ = ParseLoadavg(b)
		total, avail, err := ParseMeminfo(b)
		if err == nil && (total > 1<<63 || avail > 1<<63) {
			t.Fatalf("overflowed: %d %d", total, avail)
		}
		s := ParseOSReleasePrettyName(b)
		if len(s) > 128 {
			t.Fatalf("too long: %d", len(s))
		}
		for i := 0; i < len(s); i++ {
			if s[i] < 0x20 || s[i] >= 0x7f {
				t.Fatalf("non-printable byte %x", s[i])
			}
		}
	})
}
