//go:build integration

package httpapi

import (
	"testing"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/pdns/pdnstest"
)

func TestDNSZones(t *testing.T) {
	fake, url := pdnstest.Start(t)
	c, err := pdns.New(url, pdnstest.Key, []string{"ns1.panel.example", "ns2.panel.example"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORBIO_SERVER_IPS", "203.0.113.7,2001:db8::7")
	testDNS = c
	t.Cleanup(func() { testDNS = nil })
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/dns/zones"
	zone := "z" + acc.Name + ".example"

	list := b.must(200, "GET", base, nil)
	if list["enabled"] != true || len(list["nameservers"].([]any)) != 2 || len(list["server_ips"].([]any)) != 2 {
		t.Fatalf("list = %v", list)
	}
	d := b.must(201, "POST", base, map[string]any{"name": " " + zone + ". "})
	zid := d["zone"].(map[string]any)["id"].(string)
	if d["zone"].(map[string]any)["name"] != zone || len(d["records"].([]any)) != 4 {
		t.Fatalf("created %v", d)
	}
	z := fake.Zone(zone)
	if a := z[zone+"./A"]; len(a.Records) != 1 || a.Records[0].Content != "203.0.113.7" || z["www."+zone+"./AAAA"].Records[0].Content != "2001:db8::7" {
		t.Fatalf("pdns zone = %v", z)
	}
	if ns := z[zone+"./NS"]; len(ns.Records) != 2 {
		t.Fatalf("ns = %v", ns)
	}

	// Refused names: taken, public suffixes, the panel's own name servers.
	for name, want := range map[string]string{
		zone: "dns_duplicate", "co.uk": "dns_public_suffix", "panel.example": "dns_zone_reserved",
		"not a domain": "invalid_domain",
	} {
		if _, r := b.do("POST", base, map[string]any{"name": name}); r["detail"] != want {
			t.Errorf("%s: %v", name, r)
		}
	}
	// Another account may not take a name below this zone.
	other, otherEmail := e.createUser(authz.RoleUser)
	oacc := e.createAccount(other.ID)
	ob := e.browser()
	ob.login(otherEmail)
	if _, r := ob.do("POST", "/api/v1/accounts/"+oacc.ID.String()+"/dns/zones", map[string]any{"name": "shop." + zone}); r["detail"] != "dns_zone_taken" {
		t.Errorf("sub-zone of another account: %v", r)
	}
	ob.must(404, "GET", "/api/v1/dns/zones/"+zid, nil)

	recs := "/api/v1/dns/zones/" + zid + "/records"
	mx := b.must(201, "POST", recs, map[string]any{"name": "@", "type": "MX", "content": "mail", "priority": 10})
	if mx["content"] != "mail."+zone+"." {
		t.Fatalf("mx %v", mx)
	}
	b.must(201, "POST", recs, map[string]any{"name": "_dmarc", "type": "TXT", "content": `v=DMARC1; p=none`, "ttl": 300})
	if txt := fake.Zone(zone)["_dmarc."+zone+"./TXT"]; txt.Records[0].Content != `"v=DMARC1; p=none"` || txt.TTL != 300 {
		t.Fatalf("txt %v", txt)
	}
	if mxs := fake.Zone(zone)[zone+"./MX"]; mxs.Records[0].Content != "10 mail."+zone+"." {
		t.Fatalf("pdns mx %v", mxs)
	}
	for want, req := range map[string]map[string]any{
		"dns_cname_conflict":   {"name": "www", "type": "CNAME", "content": "@"},
		"dns_not_at_apex":      {"name": "@", "type": "CNAME", "content": "x.example.net"},
		"invalid_dns_priority": {"name": "@", "type": "MX", "content": "mail"},
		"invalid_dns_content":  {"name": "@", "type": "A", "content": "2001:db8::1"},
		"invalid_dns_name":     {"name": "a b", "type": "A", "content": "192.0.2.1"},
		"dns_duplicate":        {"name": "@", "type": "MX", "content": "mail", "priority": 10},
	} {
		if _, r := b.do("POST", recs, req); r["detail"] != want {
			t.Errorf("%v: %v", req, r)
		}
	}
	// Change and delete; PowerDNS follows.
	b.must(200, "PUT", recs+"/"+mx["id"].(string), map[string]any{"name": "@", "type": "MX", "content": "mx.other.example", "priority": 5})
	if mxs := fake.Zone(zone)[zone+"./MX"]; mxs.Records[0].Content != "5 mx.other.example." {
		t.Fatalf("pdns mx after update %v", mxs)
	}
	b.must(204, "DELETE", recs+"/"+mx["id"].(string), nil)
	if _, ok := fake.Zone(zone)[zone+"./MX"]; ok {
		t.Fatal("mx still in pdns")
	}
	ob.must(404, "DELETE", recs+"/"+mx["id"].(string), nil)

	// PowerDNS refusing: nothing is stored.
	fake.SetFail(true)
	if _, r := b.do("POST", recs, map[string]any{"name": "x", "type": "A", "content": "192.0.2.9"}); r["detail"] != "dns_unavailable" {
		t.Fatalf("pdns down: %v", r)
	}
	fake.SetFail(false)
	if d := b.must(200, "GET", "/api/v1/dns/zones/"+zid, nil); len(d["records"].([]any)) != 5 {
		t.Fatalf("a refused record was stored: %v", d["records"])
	}

	// DNSSEC: on signs the zone in PowerDNS and shows the DS; off unsigns.
	zurl := "/api/v1/dns/zones/" + zid
	d = b.must(200, "PUT", zurl+"/dnssec", map[string]any{"enabled": true})
	keys, _ := d["keys"].(map[string]any)
	if !fake.Signed(zone) || d["zone"].(map[string]any)["dnssec"] != true || keys == nil || len(keys["ds"].([]any)) != 1 || len(keys["dnskey"].([]any)) != 1 {
		t.Fatalf("dnssec on: %v signed=%v", d, fake.Signed(zone))
	}
	ob.must(404, "PUT", zurl+"/dnssec", map[string]any{"enabled": false})
	// A record change keeps the zone signed (Sync sends the flag each time).
	keep := b.must(201, "POST", recs, map[string]any{"name": "keep", "type": "A", "content": "192.0.2.5"})
	if !fake.Signed(zone) {
		t.Fatal("record change unsigned the zone")
	}
	b.must(204, "DELETE", recs+"/"+keep["id"].(string), nil)
	if d = b.must(200, "PUT", zurl+"/dnssec", map[string]any{"enabled": false}); fake.Signed(zone) || d["keys"] != nil {
		t.Fatalf("dnssec off: %v", d)
	}

	// Import: a dry run changes nothing; errors refuse the import; merge adds,
	// replace removes what the file does not have.
	imp := zurl + "/import"
	file := "$TTL 300\n@ IN SOA a. b. 1 2 3 4 5\n@ NS ns.other.net.\n@ A 203.0.113.7\nftp CNAME @\n@ MX 10 mail\nmail A 192.0.2.10\nold PTR x.example.net.\n"
	plan := b.must(200, "POST", imp, map[string]any{"text": file, "dry_run": true})
	if plan["added"] != float64(3) || plan["total"] != float64(8) || len(plan["skipped"].([]any)) != 3 || len(plan["errors"].([]any)) != 0 {
		t.Fatalf("dry run %v", plan)
	}
	if fake.Zone(zone)["ftp."+zone+"./CNAME"].Name != "" {
		t.Fatal("dry run changed pdns")
	}
	if _, r := b.do("POST", imp, map[string]any{"text": "www CNAME @\n"}); r["detail"] != "dns_import_invalid" {
		t.Fatalf("cname next to www A imported: %v", r)
	}
	if bad := b.must(200, "POST", imp, map[string]any{"text": "www CNAME @\n", "dry_run": true}); len(bad["errors"].([]any)) != 1 {
		t.Fatalf("cname conflict not shown: %v", bad)
	}
	if r := b.must(200, "POST", imp, map[string]any{"text": file}); r["added"] != float64(3) {
		t.Fatalf("merge %v", r)
	}
	if c := fake.Zone(zone)["ftp."+zone+"./CNAME"]; len(c.Records) != 1 || c.TTL != 300 {
		t.Fatalf("imported cname %v", c)
	}
	r := b.must(200, "POST", imp, map[string]any{"text": file, "replace": true})
	if r["removed"] != float64(4) || r["added"] != float64(0) || r["total"] != float64(4) {
		t.Fatalf("replace %v", r)
	}
	if z := fake.Zone(zone); z["www."+zone+"./A"].Name != "" || z["mail."+zone+"./A"].Name == "" {
		t.Fatalf("after replace %v", z)
	}

	b.must(204, "DELETE", "/api/v1/dns/zones/"+zid, nil)
	if fake.Zone(zone) != nil {
		t.Fatal("zone still in pdns")
	}
	for _, a := range []string{"dns.zone.create", "dns.record.create", "dns.record.update", "dns.record.delete", "dns.zone.delete", "dns.dnssec.on", "dns.dnssec.off", "dns.zone.import"} {
		if e.auditCount(a, zid) < 1 {
			t.Errorf("audit %s missing", a)
		}
	}
}

func TestDNSOff(t *testing.T) {
	e := newEnv(t)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/dns/zones"
	if l := b.must(200, "GET", base, nil); l["enabled"] != false {
		t.Fatalf("list %v", l)
	}
	if _, r := b.do("POST", base, map[string]any{"name": "off.example"}); r["detail"] != "dns_off" {
		t.Fatalf("create with DNS off: %v", r)
	}
}
