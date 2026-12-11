package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// The firewall (PLAN P3-D4, Phase 3 step 5): one nftables table of our own,
// "inet orbiopanel", replaced whole in one atomic nft run. Other tables
// (Docker's among them) are never touched.

// FirewallTable is the only table the agent writes.
const FirewallTable = "orbiopanel"

// Limits.
const (
	maxFirewallPorts  = 100
	maxFirewallBlocks = 10_000
	maxRuleset        = 256 << 10
	nftTimeout        = 30 * time.Second
)

var (
	errFirewallOff     = status.Error(codes.FailedPrecondition, "firewall_unavailable")
	errInvalidFirewall = status.Error(codes.InvalidArgument, "invalid_firewall_request")
	errFirewallFailed  = status.Error(codes.Internal, "firewall_failed")
)

// FirewallConfig turns the firewall on. Nft runs nft with args and stdin
// and returns its stdout; nil means off.
type FirewallConfig struct {
	SSHPort uint32
	Nft     func(ctx context.Context, args []string, stdin []byte) ([]byte, error)
}

// HostNft runs the host's nft (production).
func HostNft(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	var out bytes.Buffer
	_, err := execsafe.RunStream(ctx, execsafe.Nft, args, execsafe.Options{Timeout: nftTimeout},
		execsafe.Stream{Stdin: bytes.NewReader(stdin), Stdout: &out})
	return out.Bytes(), err
}

// ContainerNft runs nft inside a container, in its network namespace
// (development and tests: the machine's own firewall stays untouched).
func ContainerNft(d *Docker, name string) func(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	return func(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, nftTimeout)
		defer cancel()
		res, err := d.exec(ctx, name, execSpec{
			User: "0:0", Cmd: append([]string{"nft"}, args...), Stdin: stdin,
			MaxStdout: maxRuleset, MaxStderr: 4096,
		})
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("nft exited with %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		return res.Stdout, nil
	}
}

// fwMu serialises firewall changes.
var fwMu sync.Mutex

// firewallRules is a checked FirewallApply request.
type firewallRules struct {
	TCP, UDP   []uint32
	Block4     []string
	Block6     []string
	SSHPort    uint32
	AlwaysOpen []uint32
}

func ports(in []uint32, always []uint32) ([]uint32, error) {
	if len(in) > maxFirewallPorts {
		return nil, errInvalidFirewall
	}
	out := slices.Clone(always)
	for _, p := range in {
		if p == 0 || p > 65535 {
			return nil, errInvalidFirewall
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// checkFirewall validates and normalises a request.
func checkFirewall(req *agentv1.FirewallApplyRequest, sshPort uint32, mail bool) (firewallRules, error) {
	r := firewallRules{SSHPort: sshPort, AlwaysOpen: alwaysOpen(sshPort, mail)}
	var err error
	if r.TCP, err = ports(req.GetTcpPorts(), r.AlwaysOpen); err != nil {
		return r, err
	}
	if r.UDP, err = ports(req.GetUdpPorts(), nil); err != nil {
		return r, err
	}
	if len(req.GetBlocked()) > maxFirewallBlocks {
		return r, errInvalidFirewall
	}
	seen := map[netip.Prefix]bool{}
	for _, b := range req.GetBlocked() {
		p, err := ParseBlock(b)
		if err != nil {
			return r, errInvalidFirewall
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		if p.Addr().Is4() {
			r.Block4 = append(r.Block4, p.String())
		} else {
			r.Block6 = append(r.Block6, p.String())
		}
	}
	slices.Sort(r.Block4)
	slices.Sort(r.Block6)
	return r, nil
}

// alwaysOpen are the ports no setting can close: SSH, the web and, when the
// server handles mail, SMTP (25, 465, 587) and IMAP (993).
func alwaysOpen(ssh uint32, mail bool) []uint32 {
	out := []uint32{ssh, 80, 443}
	if mail {
		out = append(out, 25, 465, 587, 993)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ParseBlock parses an address or network to block and returns it masked.
// IPv4-mapped IPv6 is unmapped; networks wider than /8 (IPv4) or /32
// (IPv6), loopback, unspecified and multicast are refused.
func ParseBlock(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	var p netip.Prefix
	if strings.Contains(s, "%") {
		return p, errors.New("zone not allowed")
	}
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return p, err
		}
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return p, err
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if a := p.Addr(); a.Is4In6() {
		bits := p.Bits() - 96
		if bits < 0 {
			return p, errors.New("too wide")
		}
		p = netip.PrefixFrom(a.Unmap(), bits)
	}
	p = p.Masked()
	a := p.Addr()
	if (a.Is4() && p.Bits() < 8) || (!a.Is4() && p.Bits() < 32) {
		return p, errors.New("too wide")
	}
	if a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() {
		return p, errors.New("reserved address")
	}
	return p, nil
}

func joinPorts(ps []uint32) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = fmt.Sprint(p)
	}
	return strings.Join(s, ", ")
}

// RenderFirewall writes the nft script that replaces the table. The first
// line creates the table if it is missing so the delete cannot fail; the
// whole file is one transaction.
func RenderFirewall(r firewallRules) string {
	var b strings.Builder
	set := func(name, typ string, elems []string) {
		fmt.Fprintf(&b, "\tset %s {\n\t\ttype %s\n\t\tflags interval\n\t\tauto-merge\n", name, typ)
		if len(elems) > 0 {
			fmt.Fprintf(&b, "\t\telements = { %s }\n", strings.Join(elems, ", "))
		}
		b.WriteString("\t}\n")
	}
	fmt.Fprintf(&b, "table inet %s\ndelete table inet %s\ntable inet %s {\n", FirewallTable, FirewallTable, FirewallTable)
	set("blocked4", "ipv4_addr", r.Block4)
	set("blocked6", "ipv6_addr", r.Block6)
	b.WriteString("\tchain input {\n\t\ttype filter hook input priority filter - 10; policy drop;\n")
	b.WriteString("\t\tiif \"lo\" accept\n")
	b.WriteString("\t\tip saddr @blocked4 counter drop\n\t\tip6 saddr @blocked6 counter drop\n")
	b.WriteString("\t\tct state established,related accept\n\t\tct state invalid drop\n")
	// Containers reach host services (the database socket's TCP twin, DNS)
	// over Docker's bridges.
	b.WriteString("\t\tiifname { \"docker0\", \"br-*\" } accept\n")
	// ICMP (1) and ICMPv6 (58) by number: names need /etc/protocols.
	b.WriteString("\t\tmeta l4proto { 1, 58 } accept\n")
	fmt.Fprintf(&b, "\t\ttcp dport { %s } accept\n", joinPorts(r.TCP))
	if len(r.UDP) > 0 {
		fmt.Fprintf(&b, "\t\tudp dport { %s } accept\n", joinPorts(r.UDP))
	}
	b.WriteString("\t\tcounter comment \"dropped by orbiopanel\"\n\t}\n")
	b.WriteString("\tchain forward {\n\t\ttype filter hook forward priority filter - 10; policy accept;\n")
	b.WriteString("\t\tip saddr @blocked4 counter drop\n\t\tip6 saddr @blocked6 counter drop\n\t}\n}\n")
	return b.String()
}

// FirewallApply replaces (or removes) the table.
func (s *Service) FirewallApply(ctx context.Context, req *agentv1.FirewallApplyRequest) (*agentv1.FirewallApplyResponse, error) {
	if s.Firewall.Nft == nil {
		return nil, errFirewallOff
	}
	r, err := checkFirewall(req, s.Firewall.SSHPort, s.Mail.Run != nil)
	if err != nil {
		return nil, err
	}
	fwMu.Lock()
	defer fwMu.Unlock()
	script := fmt.Sprintf("table inet %s\ndelete table inet %s\n", FirewallTable, FirewallTable)
	if req.GetEnabled() {
		script = RenderFirewall(r)
	}
	if _, err := s.Firewall.Nft(ctx, []string{"-f", "-"}, []byte(script)); err != nil {
		slog.Warn("firewall.apply", "err", err)
		return nil, errFirewallFailed
	}
	if !req.GetEnabled() {
		return &agentv1.FirewallApplyResponse{}, nil
	}
	return &agentv1.FirewallApplyResponse{TcpPorts: r.TCP, UdpPorts: r.UDP}, nil
}

// FirewallStatus reports whether the table exists and lists it.
func (s *Service) FirewallStatus(ctx context.Context, _ *agentv1.FirewallStatusRequest) (*agentv1.FirewallStatusResponse, error) {
	if s.Firewall.Nft == nil {
		return nil, errFirewallOff
	}
	res := &agentv1.FirewallStatusResponse{AlwaysTcpPorts: alwaysOpen(s.Firewall.SSHPort, s.Mail.Run != nil)}
	out, err := s.Firewall.Nft(ctx, []string{"list", "table", "inet", FirewallTable}, nil)
	if err != nil {
		// nft fails when the table does not exist; anything else shows as
		// inactive too, and the next apply reports the real error.
		return res, nil //nolint:nilerr // absent table
	}
	res.Active = true
	if len(out) > maxRuleset {
		out = out[:maxRuleset]
	}
	res.Ruleset = strings.ToValidUTF8(string(out), "?")
	return res, nil
}
