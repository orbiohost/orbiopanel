// Package dnscheck tells whether a domain's A/AAAA records point at this
// server. It runs before certificates are requested (P1-D5) and whenever a
// user asks, so it shows the exact records to set instead of failing later.
package dnscheck

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"
)

// Statuses.
const (
	// OK: at least one record, and every A/AAAA record is one of the server's addresses.
	OK = "ok"
	// Mismatch: some record points somewhere else (all visitors or the
	// certificate check could reach the wrong server).
	Mismatch = "mismatch"
	// Missing: the name has no A or AAAA records.
	Missing = "missing"
	// Unconfigured: the panel does not know its own public addresses
	// (ORBIO_SERVER_IPS), so it can only show what it found.
	Unconfigured = "unconfigured"
	// Error: the lookup failed (timeout, SERVFAIL).
	Error = "error"
)

// Result is stored on the domain (domains.dns_check) and returned by the API.
type Result struct {
	Status   string   `json:"status" enum:"ok,mismatch,missing,unconfigured,error"`
	A        []string `json:"a" doc:"IPv4 addresses the name resolves to"`
	AAAA     []string `json:"aaaa" doc:"IPv6 addresses the name resolves to"`
	Expected []string `json:"expected" doc:"This server's public addresses: what the records should point to"`
	Error    string   `json:"error,omitempty" enum:"timeout,lookup_failed"`
}

// Resolver is the part of *net.Resolver the check uses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Timeout bounds one check (both lookups).
const Timeout = 5 * time.Second

// Check looks up host's A and AAAA records and compares them with server.
func Check(ctx context.Context, r Resolver, host string, server []netip.Addr) Result {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	res := Result{A: []string{}, AAAA: []string{}, Expected: []string{}}
	for _, a := range server {
		res.Expected = append(res.Expected, a.String())
	}
	v4, err4 := lookup(ctx, r, "ip4", host)
	v6, err6 := lookup(ctx, r, "ip6", host)
	if err := errors.Join(err4, err6); err != nil {
		res.Status = Error
		res.Error = "lookup_failed"
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			res.Error = "timeout"
		}
		return res
	}
	found := slices.Concat(v4, v6)
	for _, a := range v4 {
		res.A = append(res.A, a.String())
	}
	for _, a := range v6 {
		res.AAAA = append(res.AAAA, a.String())
	}
	switch {
	case len(found) == 0:
		res.Status = Missing
	case len(server) == 0:
		res.Status = Unconfigured
	default:
		res.Status = OK
		for _, a := range found {
			if !slices.Contains(server, a) {
				res.Status = Mismatch
				break
			}
		}
	}
	return res
}

// lookup returns the sorted, de-duplicated addresses of one family. "No such
// host" and "no records of this type" are an empty answer, not an error.
func lookup(ctx context.Context, r Resolver, network, host string) ([]netip.Addr, error) {
	addrs, err := r.LookupNetIP(ctx, network, host)
	if err != nil {
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			return nil, nil
		}
		return nil, err
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		a = a.Unmap()
		if network == "ip4" && !a.Is4() || network == "ip6" && !a.Is6() {
			continue
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(x, y netip.Addr) int { return x.Compare(y) })
	return out, nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
