package validate

import (
	"strings"
	"testing"
)

func TestFirewallBlock(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7": "203.0.113.7/32", "198.51.100.9/24": "198.51.100.0/24", "10.0.0.0/8": "10.0.0.0/8",
		"2001:db8::1": "2001:db8::1/128", "2001:db8:1::/48": "2001:db8:1::/48", "::ffff:203.0.113.7": "203.0.113.7/32",
	} {
		if p, err := FirewallBlock(in); err != nil || p.String() != want {
			t.Errorf("%q = %v %v", in, p, err)
		}
	}
	for _, in := range []string{"", "x", "0.0.0.0/0", "10.0.0.0/7", "2001::/16", "127.0.0.1", "::1", "fe80::1", "fe80::1%eth0",
		"224.0.0.1", "203.0.113.7/33", "1.2.3.4; flush ruleset", "::ffff:0:0/95"} {
		if p, err := FirewallBlock(in); err == nil {
			t.Errorf("%q accepted as %v", in, p)
		}
	}
}

func TestFirewallPorts(t *testing.T) {
	got, err := FirewallPorts([]int{443, 22, 443, 8080})
	if err != nil || len(got) != 3 || got[0] != 22 || got[2] != 8080 {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range [][]int{{0}, {65536}, {-1}, make([]int, 101)} {
		if _, err := FirewallPorts(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func FuzzFirewallBlock(f *testing.F) {
	for _, s := range []string{"203.0.113.7", "10.0.0.0/8", "2001:db8::/48", "::ffff:1.2.3.4/120", "1.2.3.4}"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, err := FirewallBlock(s)
		if err != nil {
			return
		}
		// Whatever is accepted renders as a plain prefix nft understands.
		out := p.String()
		for _, r := range out {
			if !strings.ContainsRune("0123456789abcdef.:/", r) {
				t.Fatalf("%q rendered %q", s, out)
			}
		}
		if again, err := FirewallBlock(out); err != nil || again != p {
			t.Fatalf("%q -> %q not stable: %v %v", s, out, again, err)
		}
	})
}
