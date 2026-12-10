package pdns_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns/pdnstest"
)

func TestSync(t *testing.T) {
	f, url := pdnstest.Start(t)
	c, err := pdns.New(url, pdnstest.Key, []string{"ns1.panel.example", "NS2.panel.example."})
	if err != nil {
		t.Fatal(err)
	}
	if c.SOAMbx != "hostmaster.panel.example." {
		t.Error(c.SOAMbx)
	}
	ctx := context.Background()
	a := pdns.RRSet{Name: "example.com.", Type: "A", TTL: 60, Records: []pdns.Record{{Content: "192.0.2.1"}}}
	www := pdns.RRSet{Name: "www.example.com.", Type: "CNAME", TTL: 60, Records: []pdns.Record{{Content: "example.com."}}}
	if err := c.Sync(ctx, "Example.com", []pdns.RRSet{a, www}, false); err != nil {
		t.Fatal(err)
	}
	if z := f.Zone("example.com"); len(z) != 4 { // SOA, NS, A, CNAME
		t.Fatalf("after create: %+v", z)
	}
	// Removing a record set deletes it; syncing again changes nothing.
	for range 2 {
		if err := c.Sync(ctx, "example.com", []pdns.RRSet{a}, false); err != nil {
			t.Fatal(err)
		}
	}
	z := f.Zone("example.com")
	if ns := z["example.com./NS"]; len(z) != 3 || len(ns.Records) != 2 || ns.Records[1].Content != "ns2.panel.example." {
		t.Errorf("after removal: %+v", z)
	}
	// Signing on: Keys gives the SHA-256 DS only and the DNSKEY; off again: none.
	if k, err := c.Keys(ctx, "example.com"); err != nil || len(k.DS) != 0 {
		t.Fatalf("unsigned keys %+v %v", k, err)
	}
	if err := c.Sync(ctx, "example.com", []pdns.RRSet{a}, true); err != nil || !f.Signed("example.com") {
		t.Fatal("dnssec on", err)
	}
	k, err := c.Keys(ctx, "example.com")
	if err != nil || len(k.DS) != 1 || !strings.HasPrefix(k.DS[0], "1234 13 2 ") || len(k.DNSKEY) != 1 {
		t.Fatalf("keys %+v %v", k, err)
	}
	if err := c.Sync(ctx, "example.com", []pdns.RRSet{a}, false); err != nil || f.Signed("example.com") {
		t.Fatal("dnssec off", err)
	}
	if k, err := c.Keys(ctx, "missing.example"); err != nil || len(k.DS) != 0 {
		t.Fatal("missing zone keys", err)
	}
	if err := c.Delete(ctx, "example.com"); err != nil || f.Zone("example.com") != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "example.com"); err != nil {
		t.Fatal("deleting a missing zone:", err)
	}
	f.SetFail(true)
	if err := c.Sync(ctx, "example.com", nil, false); !errors.Is(err, pdns.ErrUnavailable) {
		t.Fatal(err)
	}
	f.SetFail(false)
	bad, _ := pdns.New(url, "wrong", []string{"ns1.x.example"})
	if err := bad.Sync(ctx, "example.com", nil, false); !errors.Is(err, pdns.ErrUnavailable) {
		t.Fatal("wrong key:", err)
	}
	for _, u := range []string{"ftp://x", "nohost", ""} {
		if _, err := pdns.New(u, "k", []string{"ns1.x.example"}); err == nil {
			t.Error("accepted", u)
		}
	}
	if _, err := pdns.New(url, "", []string{"ns1.x.example"}); err == nil {
		t.Error("accepted no key")
	}
}
