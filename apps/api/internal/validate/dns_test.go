package validate

import (
	"strings"
	"testing"
)

func p(i int) *int { return &i }

func TestCheckDNSRecord(t *testing.T) {
	const z = "example.com"
	ok := []struct {
		name, typ, content string
		prio               *int
		wantName, want     string
	}{
		{"@", "A", "203.0.113.7", nil, "@", "203.0.113.7"},
		{"", "aaaa", "2001:db8::1", nil, "@", "2001:db8::1"},
		{"www.example.com.", "CNAME", "@", nil, "www", "example.com."},
		{"WWW", "CNAME", "cdn.example.net", nil, "www", "cdn.example.net."},
		{"blog", "CNAME", "pages", nil, "blog", "pages.example.com."},
		{"*.dev", "A", "198.51.100.1", nil, "*.dev", "198.51.100.1"},
		{"@", "MX", "mail", p(10), "@", "mail.example.com."},
		{"@", "MX", ".", p(0), "@", "."},
		{"_dmarc", "TXT", `v=DMARC1; p=none; rua="x"`, nil, "_dmarc", `v=DMARC1; p=none; rua="x"`},
		{"_sip._tcp", "SRV", "5 5060 sip.example.com", p(10), "_sip._tcp", "5 5060 sip.example.com."},
		{"@", "CAA", `0 issue "letsencrypt.org"`, nil, "@", `0 issue "letsencrypt.org"`},
		{"@", "CAA", `0 issuewild ;`, nil, "@", `0 issuewild ";"`},
		{"sub", "NS", "ns1.other.net", nil, "sub", "ns1.other.net."},
	}
	for _, c := range ok {
		r, err := CheckDNSRecord(z, c.name, c.typ, c.content, 0, c.prio)
		if err != nil || r.Name != c.wantName || r.Content != c.want || r.TTL != DNSDefaultTTL {
			t.Errorf("%q %s %q: %+v %v", c.name, c.typ, c.content, r, err)
		}
	}
	bad := []struct {
		name, typ, content string
		ttl                int
		prio               *int
	}{
		{"@", "A", "2001:db8::1", 0, nil},
		{"@", "A", "::ffff:1.2.3.4", 0, nil},
		{"@", "AAAA", "::ffff:1.2.3.4", 0, nil},
		{"@", "CNAME", "x.example.net", 0, nil},
		{"@", "NS", "ns.example.net", 0, nil},
		{"www.other.com.", "A", "1.2.3.4", 0, nil},
		{"a b", "A", "1.2.3.4", 0, nil},
		{"x.*", "A", "1.2.3.4", 0, nil},
		{"@", "A", "1.2.3.4", 30, nil},
		{"@", "A", "1.2.3.4", 0, p(1)},
		{"@", "MX", "mail", 0, nil},
		{"@", "MX", "mail", 0, p(70000)},
		{"@", "TXT", "a\nb", 0, nil},
		{"@", "TXT", strings.Repeat("a", 4097), 0, nil},
		{"sip", "SRV", "5 5060 sip", 0, p(1)},
		{"_sip._tcp", "SRV", "5 99999 sip", 0, p(1)},
		{"@", "CAA", `1 issue "x"`, 0, nil},
		{"@", "CAA", `0 tbs "x"`, 0, nil},
		{"@", "CAA", `0 issue "a"b"`, 0, nil},
		{"@", "SOA", "x", 0, nil},
		{"@", "CNAME", "a..b", 0, nil},
	}
	for _, c := range bad {
		if r, err := CheckDNSRecord(z, c.name, c.typ, c.content, c.ttl, c.prio); err == nil {
			t.Errorf("accepted %q %s %q: %+v", c.name, c.typ, c.content, r)
		}
	}
}

func TestPDNSContent(t *testing.T) {
	r := DNSRecord{Type: "TXT", Content: `say "hi" \o/`}
	if got := r.PDNSContent(); got != `"say \"hi\" \\o/"` {
		t.Errorf("txt: %s", got)
	}
	long := DNSRecord{Type: "TXT", Content: strings.Repeat("a", 300)}
	if got := long.PDNSContent(); got != `"`+strings.Repeat("a", 255)+`" "`+strings.Repeat("a", 45)+`"` {
		t.Errorf("long txt: %s", got)
	}
	mx := DNSRecord{Name: "@", Type: "MX", Content: "mail.example.com.", Priority: p(5)}
	if mx.PDNSContent() != "5 mail.example.com." || mx.FQDN("example.com") != "example.com." {
		t.Error("mx")
	}
}

func FuzzDNSRecord(f *testing.F) {
	for _, s := range []string{"www", "@", "_sip._tcp", "*.a"} {
		f.Add(s, "TXT", `v=spf1 -all`)
	}
	f.Add("@", "CAA", `0 issue "x"`)
	f.Fuzz(func(t *testing.T, name, typ, content string) {
		r, err := CheckDNSRecord("example.com", name, typ, content, 0, nil)
		if err != nil {
			return
		}
		out := r.PDNSContent() + r.FQDN("example.com")
		for _, c := range []byte(out) {
			if c < 0x20 || c > 0x7e {
				t.Fatalf("control byte in %q", out)
			}
		}
		if r.Type != "TXT" && strings.ContainsAny(r.Content, "\\\n") {
			t.Fatalf("content %q", r.Content)
		}
	})
}
