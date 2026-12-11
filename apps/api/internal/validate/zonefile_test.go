package validate

import (
	"strings"
	"testing"
)

func TestParseZoneFile(t *testing.T) {
	text := `; exported from somewhere
$ORIGIN example.com.
$TTL 1h
@   IN SOA ns1.other.net. host.other.net. ( 2024010101 ; serial
        7200 3600 1209600 300 )
    IN NS  ns1.other.net.
@ 300 IN A 192.0.2.1
www     CNAME @
mail    IN 600 A 192.0.2.2
        AAAA 2001:db8::2
@       MX 10 mail
@       MX 20 mx.backup.net.
@       TXT "v=spf1 a mx" " -all"
_dmarc  TXT ( "v=DMARC1; p=none;"
              " rua=mailto:d@example.com" )
long    TXT "a\"b" "\065\066"
_sip._tcp SRV 10 5 5060 sip
@       CAA 0 issue "letsencrypt.org"
sub     NS ns1.sub
short   30 A 192.0.2.3
@       PTR x.example.net.
@       CH TXT "chaos"
www     CNAME @
$ORIGIN dev.example.com.
api     A 192.0.2.4
`
	zf := ParseZoneFile("example.com", text)
	if len(zf.Errors) != 0 {
		t.Fatalf("errors: %+v", zf.Errors)
	}
	got := map[string]ZoneRecord{}
	for _, r := range zf.Records {
		got[r.Name+" "+r.Type+" "+r.Content] = r
	}
	want := map[string]int{ // record → line
		"@ A 192.0.2.1":          7,
		"www CNAME example.com.": 8,
		"mail A 192.0.2.2":       9,
		"mail AAAA 2001:db8::2":  10,
		"@ MX mail.example.com.": 11,
		"@ MX mx.backup.net.":    12,
		"@ TXT v=spf1 a mx -all": 13,
		"_dmarc TXT v=DMARC1; p=none; rua=mailto:d@example.com": 14,
		`long TXT a"bAB`:                        16,
		"_sip._tcp SRV 5 5060 sip.example.com.": 17,
		`@ CAA 0 issue "letsencrypt.org"`:       18,
		"sub NS ns1.sub.example.com.":           19,
		"short A 192.0.2.3":                     20,
		"api.dev A 192.0.2.4":                   25,
	}
	for k, line := range want {
		r, ok := got[k]
		if !ok {
			t.Errorf("missing %q", k)
			continue
		}
		if r.Line != line {
			t.Errorf("%q on line %d, want %d", k, r.Line, line)
		}
	}
	if len(zf.Records) != len(want) {
		t.Errorf("%d records, want %d: %+v", len(zf.Records), len(want), zf.Records)
	}
	if r := got["@ A 192.0.2.1"]; r.TTL != 300 {
		t.Errorf("explicit TTL %d", r.TTL)
	}
	if r := got["www CNAME example.com."]; r.TTL != 3600 {
		t.Errorf("$TTL %d", r.TTL)
	}
	if r := got["mail A 192.0.2.2"]; r.TTL != 600 {
		t.Errorf("class before TTL %d", r.TTL)
	}
	if r := got["short A 192.0.2.3"]; r.TTL != DNSMinTTL {
		t.Errorf("short TTL not raised: %d", r.TTL)
	}
	if r := got["@ MX mx.backup.net."]; r.Priority == nil || *r.Priority != 20 {
		t.Errorf("MX priority %+v", r.Priority)
	}
	skipped := map[int]string{}
	for _, p := range zf.Skipped {
		skipped[p.Line] = p.Code
	}
	wantSkip := map[int]string{4: ZoneManaged, 6: ZoneManaged, 21: ZoneType, 22: ZoneClass, 23: ZoneDuplicate}
	for line, code := range wantSkip {
		if skipped[line] != code {
			t.Errorf("line %d skipped as %q, want %q", line, skipped[line], code)
		}
	}
	if len(zf.Skipped) != len(wantSkip) {
		t.Errorf("skipped %+v", zf.Skipped)
	}
}

func TestParseZoneFileErrors(t *testing.T) {
	cases := map[string]struct {
		text string
		line int
		code string
	}{
		"unbalanced":     {"@ A 192.0.2.1\n@ TXT ( \"x\"\n", 3, ZoneSyntax},
		"close bracket":  {"@ A 192.0.2.1 )\n", 1, ZoneSyntax},
		"open quote":     {"@ TXT \"abc\n", 1, ZoneSyntax},
		"include":        {"$INCLUDE /etc/passwd\n", 1, ZoneDirective},
		"generate":       {"$GENERATE 1-9 host$ A 192.0.2.$\n", 1, ZoneDirective},
		"outside":        {"www.example.net. A 192.0.2.1\n", 1, "invalid_dns_name"},
		"origin outside": {"$ORIGIN example.net.\n", 1, "invalid_dns_name"},
		"bad A":          {"@ A 2001:db8::1\n", 1, "invalid_dns_content"},
		"mx fields":      {"@ MX mail\n", 1, ZoneSyntax},
		"apex cname":     {"@ CNAME other.example.net.\n", 1, "dns_not_at_apex"},
		"no owner":       {"  A 192.0.2.1\n", 1, ZoneSyntax},
		"no type":        {"www 300 IN\n", 1, ZoneSyntax},
		"bad ttl":        {"$TTL forever\n", 1, "invalid_dns_ttl"},
		"bad escape":     {"@ TXT \"\\999\"\n", 1, ZoneSyntax},
		"binary txt":     {"@ TXT \"\\007\"\n", 1, "invalid_dns_content"},
	}
	for name, c := range cases {
		zf := ParseZoneFile("example.com", c.text)
		if len(zf.Errors) != 1 || zf.Errors[0].Line != c.line || zf.Errors[0].Code != c.code {
			t.Errorf("%s: errors %+v, want line %d %s", name, zf.Errors, c.line, c.code)
		}
	}
	if zf := ParseZoneFile("example.com", strings.Repeat("\n", zoneFileMaxLines+1)); len(zf.Errors) != 1 {
		t.Error("too many lines accepted")
	}
}

func TestZoneTTL(t *testing.T) {
	for s, want := range map[string]int{"300": 300, "1h": 3600, "1h30m": 5400, "2D": 172800, "1w": 604800} {
		if n, ok := zoneTTL(s); !ok || n != want {
			t.Errorf("%s = %d %v", s, n, ok)
		}
	}
	for _, s := range []string{"", "h", "1x", "-5", "1h5"} {
		if _, ok := zoneTTL(s); ok {
			t.Errorf("%q accepted", s)
		}
	}
}

func FuzzParseZoneFile(f *testing.F) {
	f.Add("@ 300 IN A 192.0.2.1\nwww CNAME @\n@ TXT ( \"a\" \"b\" )\n")
	f.Add("$ORIGIN sub.example.com.\n$TTL 1h\nx MX 10 mail\n")
	f.Fuzz(func(t *testing.T, text string) {
		zf := ParseZoneFile("example.com", text)
		for _, r := range zf.Records {
			// Every record must pass the same check as one typed in the panel.
			if _, err := CheckDNSRecord("example.com", r.Name, r.Type, r.Content, r.TTL, r.Priority); err != nil {
				t.Fatalf("record %+v fails its own check: %v", r, err)
			}
		}
	})
}
