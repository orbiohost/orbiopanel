package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

func TestParseBlock(t *testing.T) {
	good := map[string]string{
		"203.0.113.7":         "203.0.113.7/32",
		"198.51.100.9/24":     "198.51.100.0/24",
		"10.0.0.0/8":          "10.0.0.0/8",
		"2001:db8::1":         "2001:db8::1/128",
		"2001:db8:1::/48":     "2001:db8:1::/48",
		"::ffff:203.0.113.7":  "203.0.113.7/32",
		"::ffff:10.0.0.0/104": "10.0.0.0/8",
	}
	for in, want := range good {
		p, err := ParseBlock(" " + in + " ")
		if err != nil || p.String() != want {
			t.Errorf("%q = %v, %v; want %s", in, p, err, want)
		}
	}
	for _, in := range []string{"", "x", "0.0.0.0/0", "10.0.0.0/7", "2001::/16", "127.0.0.1", "::1", "0.0.0.0",
		"224.0.0.1", "fe80::1%eth0", "203.0.113.7/33", "203.0.113.7 ; flush ruleset", "1.2.3.4}"} {
		if p, err := ParseBlock(in); err == nil {
			t.Errorf("%q accepted as %v", in, p)
		}
	}
}

func TestRenderFirewall(t *testing.T) {
	r, err := checkFirewall(&agentv1.FirewallApplyRequest{
		Enabled: true, TcpPorts: []uint32{8080, 443, 53}, UdpPorts: []uint32{53},
		Blocked: []string{"198.51.100.7", "2001:db8::/48", "198.51.100.7/32"},
	}, 2222, false)
	if err != nil {
		t.Fatal(err)
	}
	got := RenderFirewall(r)
	for _, want := range []string{
		"table inet orbiopanel\ndelete table inet orbiopanel\ntable inet orbiopanel {\n",
		"elements = { 198.51.100.7/32 }", "elements = { 2001:db8::/48 }",
		"policy drop;", "tcp dport { 53, 80, 443, 2222, 8080 } accept", "udp dport { 53 } accept",
		"ip saddr @blocked4 counter drop", "chain forward",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "elements") != 2 {
		t.Errorf("duplicate block rendered twice?\n%s", got)
	}
	// No UDP ports: no udp rule; no blocks: empty sets.
	r, _ = checkFirewall(&agentv1.FirewallApplyRequest{Enabled: true}, 22, false)
	got = RenderFirewall(r)
	if strings.Contains(got, "udp dport") || strings.Contains(got, "elements") || !strings.Contains(got, "tcp dport { 22, 80, 443 }") {
		t.Errorf("minimal\n%s", got)
	}
	// A mail server's ports stay open.
	r, _ = checkFirewall(&agentv1.FirewallApplyRequest{Enabled: true}, 22, true)
	if got = RenderFirewall(r); !strings.Contains(got, "tcp dport { 22, 25, 80, 443, 465, 587, 993 }") {
		t.Errorf("mail\n%s", got)
	}
	for _, bad := range []*agentv1.FirewallApplyRequest{
		{TcpPorts: []uint32{0}}, {UdpPorts: []uint32{70000}}, {Blocked: []string{"0.0.0.0/0"}},
		{TcpPorts: make([]uint32, 101)},
	} {
		if _, err := checkFirewall(bad, 22, false); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestFirewallApply(t *testing.T) {
	var calls [][]string
	var scripts []string
	fail := false
	s := &Service{Firewall: FirewallConfig{SSHPort: 22, Nft: func(_ context.Context, args []string, stdin []byte) ([]byte, error) {
		calls = append(calls, args)
		scripts = append(scripts, string(stdin))
		if fail {
			return nil, errors.New("nft: syntax error")
		}
		return []byte("table inet orbiopanel {}\n"), nil
	}}}
	res, err := s.FirewallApply(context.Background(), &agentv1.FirewallApplyRequest{Enabled: true, TcpPorts: []uint32{3306}})
	if err != nil || len(res.GetTcpPorts()) != 4 || strings.Join(calls[0], " ") != "-f -" || !strings.Contains(scripts[0], "3306") {
		t.Fatalf("%v %v %v", res, err, calls)
	}
	if _, err := s.FirewallApply(context.Background(), &agentv1.FirewallApplyRequest{}); err != nil || scripts[1] != "table inet orbiopanel\ndelete table inet orbiopanel\n" {
		t.Fatalf("disable: %v %q", err, scripts[1])
	}
	fail = true
	if _, err := s.FirewallApply(context.Background(), &agentv1.FirewallApplyRequest{Enabled: true}); !errors.Is(err, errFirewallFailed) {
		t.Fatalf("failure: %v", err)
	}
	if st, err := s.FirewallStatus(context.Background(), nil); err != nil || st.GetActive() {
		t.Fatalf("status after failure %v %v", st, err)
	}
	fail = false
	if st, _ := s.FirewallStatus(context.Background(), nil); !st.GetActive() || st.GetRuleset() == "" || len(st.GetAlwaysTcpPorts()) != 3 {
		t.Fatalf("status %v", st)
	}
	off := &Service{}
	if _, err := off.FirewallApply(context.Background(), &agentv1.FirewallApplyRequest{}); !errors.Is(err, errFirewallOff) {
		t.Fatalf("off: %v", err)
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestParseSSHD(t *testing.T) {
	root := t.TempDir()
	etc := filepath.Join(root, "etc")
	if st := ParseSSHD(etc); st.Installed {
		t.Fatal("no sshd_config means not installed")
	}
	write(t, filepath.Join(etc, "ssh", "sshd_config"), "# comment\nInclude /etc/ssh/sshd_config.d/*.conf\nPermitRootLogin yes\nPasswordAuthentication yes\nMatch User x\n  PasswordAuthentication no\n")
	if st := ParseSSHD(etc); !st.Installed || st.PermitRootLogin != "yes" || !st.PasswordAuthOK {
		t.Fatalf("main only %+v", st)
	}
	// A drop-in read through Include wins: first value counts.
	write(t, filepath.Join(etc, "ssh", "sshd_config.d", "50-cloud.conf"), "PasswordAuthentication no\n")
	write(t, filepath.Join(etc, "ssh", "sshd_config.d", "10-root.conf"), "PermitRootLogin=without-password # old name\n")
	if st := ParseSSHD(etc); st.PermitRootLogin != "prohibit-password" || st.PasswordAuthOK {
		t.Fatalf("with includes %+v", st)
	}
	// Defaults when nothing is set.
	write(t, filepath.Join(etc, "ssh", "sshd_config"), "Port 22\n")
	if st := ParseSSHD(etc); st.PermitRootLogin != "prohibit-password" || !st.PasswordAuthOK {
		t.Fatalf("defaults %+v", st)
	}
}

func TestParseUpdates(t *testing.T) {
	for in, want := range map[string][2]int32{
		"\n12 updates can be applied immediately.\n3 of these updates are standard security updates.\nTo see these additional updates run: apt list --upgradable\n": {12, 3},
		"1 update can be applied immediately.\n":  {1, 0},
		"0 updates can be applied immediately.\n": {0, 0},
		"\n":      {0, 0},
		"garbage": {-1, -1},
	} {
		a, s := ParseUpdates([]byte(in))
		if a != want[0] || s != want[1] {
			t.Errorf("%q = %d,%d want %v", in, a, s, want)
		}
	}
	if a, s := ParseUpdates(nil); a != -1 || s != -1 {
		t.Error("nil")
	}
}

func TestSecurityChecks(t *testing.T) {
	root := t.TempDir()
	etc := filepath.Join(root, "etc")
	write(t, filepath.Join(etc, "ssh", "sshd_config"), "PermitRootLogin no\nPasswordAuthentication no\n")
	write(t, filepath.Join(root, "var", "lib", "update-notifier", "updates-available"), "5 updates can be applied immediately.\n2 of these updates are standard security updates.\n")
	write(t, filepath.Join(root, "var", "run", "reboot-required"), "*** System restart required ***\n")
	s := &Service{EtcRoot: etc}
	r, err := s.SecurityChecks(context.Background(), nil)
	if err != nil || r.GetSshPermitRootLogin() != "no" || r.SshPasswordAuthentication == nil || r.GetSshPasswordAuthentication() ||
		r.GetPendingUpdates() != 5 || r.GetPendingSecurityUpdates() != 2 || !r.GetRebootRequired() {
		t.Fatalf("%v %v", r, err)
	}
}
