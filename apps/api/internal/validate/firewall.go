package validate

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
)

// Firewall input (PLAN P3-D4). The agent checks the same rules again.

// Errors.
var (
	ErrBlock     = errors.New("invalid address or network")
	ErrBlockWide = errors.New("network too wide")
	ErrPorts     = errors.New("invalid port list")
)

// MaxFirewallPorts bounds each port list.
const MaxFirewallPorts = 100

// FirewallBlock parses an address or network to block and returns it
// masked ("203.0.113.0/24"). IPv4-mapped IPv6 is unmapped. Networks wider
// than /8 (IPv4) or /32 (IPv6), loopback, unspecified, link-local and
// multicast addresses are refused.
func FirewallBlock(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	var p netip.Prefix
	if s == "" || len(s) > 64 || strings.Contains(s, "%") {
		return p, ErrBlock
	}
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return p, ErrBlock
		}
	} else {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return p, ErrBlock
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if a := p.Addr(); a.Is4In6() {
		if p.Bits() < 96 {
			return p, ErrBlockWide
		}
		p = netip.PrefixFrom(a.Unmap(), p.Bits()-96)
	}
	p = p.Masked()
	a := p.Addr()
	if (a.Is4() && p.Bits() < 8) || (!a.Is4() && p.Bits() < 32) {
		return p, ErrBlockWide
	}
	if a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() {
		return p, ErrBlock
	}
	return p, nil
}

// FirewallPorts checks a port list and returns it sorted without repeats.
func FirewallPorts(in []int) ([]int32, error) {
	if len(in) > MaxFirewallPorts {
		return nil, ErrPorts
	}
	out := make([]int32, 0, len(in))
	for _, p := range in {
		if p < 1 || p > 65535 {
			return nil, ErrPorts
		}
		out = append(out, int32(p)) // #nosec G115 -- checked above
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
