package dnscheck

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
)

type fakeResolver map[string][]netip.Addr // "ip4 host" -> answers

func (f fakeResolver) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	if host == "broken.example" {
		return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	}
	if host == "slow.example" {
		return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
	}
	a, ok := f[network+" "+host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return a, nil
}

func ips(s ...string) []netip.Addr {
	out := make([]netip.Addr, len(s))
	for i, x := range s {
		out[i] = netip.MustParseAddr(x)
	}
	return out
}

func TestCheck(t *testing.T) {
	server := ips("203.0.113.10", "2001:db8::10")
	r := fakeResolver{
		"ip4 good.example":      ips("203.0.113.10", "203.0.113.10"),
		"ip6 good.example":      ips("2001:db8::10"),
		"ip4 v4only.example":    ips("::ffff:203.0.113.10"), // v4-mapped answers are unmapped
		"ip4 elsewhere.example": ips("198.51.100.7"),
		"ip4 mixed.example":     ips("203.0.113.10", "198.51.100.7"),
	}
	cases := []struct {
		host, status string
		a, aaaa      []string
		errCode      string
	}{
		{"good.example", OK, []string{"203.0.113.10"}, []string{"2001:db8::10"}, ""},
		{"v4only.example", OK, []string{"203.0.113.10"}, []string{}, ""},
		{"elsewhere.example", Mismatch, []string{"198.51.100.7"}, []string{}, ""},
		{"mixed.example", Mismatch, []string{"198.51.100.7", "203.0.113.10"}, []string{}, ""},
		{"nothing.example", Missing, []string{}, []string{}, ""},
		{"broken.example", Error, []string{}, []string{}, "lookup_failed"},
		{"slow.example", Error, []string{}, []string{}, "timeout"},
	}
	for _, c := range cases {
		got := Check(context.Background(), r, c.host, server)
		if got.Status != c.status || !slices.Equal(got.A, c.a) || !slices.Equal(got.AAAA, c.aaaa) || got.Error != c.errCode {
			t.Errorf("%s: got %+v", c.host, got)
		}
		if !slices.Equal(got.Expected, []string{"203.0.113.10", "2001:db8::10"}) {
			t.Errorf("%s: expected = %v", c.host, got.Expected)
		}
	}
	// Without configured server addresses the records are shown, not judged.
	if got := Check(context.Background(), r, "good.example", nil); got.Status != Unconfigured || len(got.A) != 1 {
		t.Errorf("unconfigured: %+v", got)
	}
	if got := Check(context.Background(), r, "nothing.example", nil); got.Status != Missing {
		t.Errorf("unconfigured + missing: %+v", got)
	}
}

func TestCheckHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := Check(ctx, ctxResolver{}, "x.example", nil)
	if got.Status != Error {
		t.Fatalf("got %+v", got)
	}
}

type ctxResolver struct{}

func (ctxResolver) LookupNetIP(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	<-ctx.Done()
	return nil, errors.Join(ctx.Err())
}
