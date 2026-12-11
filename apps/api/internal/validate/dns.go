package validate

import (
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// DNS records (PLAN P3-D2): typed, checked and normalised before they reach
// the database or PowerDNS. Nothing is passed through as free zone text.

// DNS record errors; the API turns each into its own problem code.
var (
	ErrDNSName    = errors.New("invalid_dns_name")
	ErrDNSType    = errors.New("invalid_dns_type")
	ErrDNSContent = errors.New("invalid_dns_content")
	ErrDNSTTL     = errors.New("invalid_dns_ttl")
	ErrDNSPrio    = errors.New("invalid_dns_priority")
	ErrDNSApex    = errors.New("dns_not_at_apex")
)

// DNSTypes are the record types the panel manages.
var DNSTypes = []string{"A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA", "NS"}

// DNS TTL bounds and default, in seconds.
const (
	DNSMinTTL     = 60
	DNSMaxTTL     = 86400
	DNSDefaultTTL = 3600
)

var (
	// Owner names may hold underscores (_dmarc, _sip._tcp) and a leading '*'.
	dnsOwnerLabelRe = regexp.MustCompile(`^(?:[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?)$`)
	caaValueRe      = regexp.MustCompile(`^[\x21\x23-\x7e]([\x20\x21\x23-\x7e]{0,253}[\x21\x23-\x7e])?$|^;$`)
)

// DNSRecord is a checked record. Name is relative to the zone ('@' for the
// apex); Content is in PowerDNS's form without the priority (names end in a
// dot; TXT is the raw text, unquoted).
type DNSRecord struct {
	Name     string
	Type     string
	Content  string
	TTL      int
	Priority *int
}

// DNSOwnerName turns '@', ”, a relative name or a name inside the zone
// (with or without a trailing dot) into the relative form.
func DNSOwnerName(name, zone string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	zone = strings.ToLower(zone)
	if n == "" || n == "@" || n == zone || n == zone+"." {
		return "@", nil
	}
	if strings.HasSuffix(n, ".") {
		// Fully qualified: must be inside the zone.
		n = strings.TrimSuffix(n, ".")
		if !strings.HasSuffix(n, "."+zone) {
			return "", ErrDNSName
		}
		n = strings.TrimSuffix(n, "."+zone)
	} else if strings.HasSuffix(n, "."+zone) {
		n = strings.TrimSuffix(n, "."+zone)
	}
	if len(n)+1+len(zone) > 253 {
		return "", ErrDNSName
	}
	for i, l := range strings.Split(n, ".") {
		if i == 0 && l == "*" {
			continue
		}
		if !dnsOwnerLabelRe.MatchString(l) {
			return "", ErrDNSName
		}
	}
	return n, nil
}

// dnsTarget checks a host name a record points to: '@' is the zone apex, a
// name with a dot is fully qualified, a single label is inside the zone.
// It returns the name fully qualified with a trailing dot.
func dnsTarget(t, zone string) (string, error) {
	t = strings.ToLower(strings.TrimSpace(t))
	switch {
	case t == "@":
		return zone + ".", nil
	case !strings.Contains(strings.TrimSuffix(t, "."), "."):
		t = strings.TrimSuffix(t, ".") + "." + zone
	}
	d, err := Domain(t)
	if err != nil {
		return "", ErrDNSContent
	}
	return d + ".", nil
}

// CheckDNSRecord validates one record for a zone.
func CheckDNSRecord(zone, name, typ, content string, ttl int, prio *int) (DNSRecord, error) {
	r := DNSRecord{Type: strings.ToUpper(strings.TrimSpace(typ)), TTL: ttl}
	var err error
	if r.Name, err = DNSOwnerName(name, zone); err != nil {
		return r, err
	}
	if r.TTL == 0 {
		r.TTL = DNSDefaultTTL
	}
	if r.TTL < DNSMinTTL || r.TTL > DNSMaxTTL {
		return r, ErrDNSTTL
	}
	needsPrio := r.Type == "MX" || r.Type == "SRV"
	if needsPrio != (prio != nil) || (prio != nil && (*prio < 0 || *prio > 65535)) {
		return r, ErrDNSPrio
	}
	if prio != nil {
		p := *prio
		r.Priority = &p
	}
	content = strings.TrimSpace(content)
	switch r.Type {
	case "A", "AAAA":
		a, err := netip.ParseAddr(content)
		if err != nil || a.Zone() != "" || (r.Type == "A") != a.Is4() || a.Is4In6() {
			return r, ErrDNSContent
		}
		r.Content = a.String()
	case "CNAME", "NS":
		if r.Name == "@" {
			return r, ErrDNSApex // the apex has the zone's own SOA and NS
		}
		if r.Content, err = dnsTarget(content, zone); err != nil {
			return r, err
		}
	case "MX":
		if content == "." { // null MX (RFC 7505): this domain takes no mail
			r.Content = "."
			break
		}
		if r.Content, err = dnsTarget(content, zone); err != nil {
			return r, err
		}
	case "TXT":
		if content == "" || len(content) > 4096 {
			return r, ErrDNSContent
		}
		for _, c := range []byte(content) {
			if c < 0x20 || c > 0x7e {
				return r, ErrDNSContent
			}
		}
		r.Content = content
	case "SRV":
		// Owner _service._proto[.name]; content "weight port target".
		if l := strings.Split(r.Name, "."); len(l) < 2 || !strings.HasPrefix(l[0], "_") || !strings.HasPrefix(l[1], "_") {
			return r, ErrDNSName
		}
		f := strings.Fields(content)
		if len(f) != 3 {
			return r, ErrDNSContent
		}
		w, err1 := strconv.ParseUint(f[0], 10, 16)
		p, err2 := strconv.ParseUint(f[1], 10, 16)
		if err1 != nil || err2 != nil {
			return r, ErrDNSContent
		}
		target := "."
		if f[2] != "." {
			if target, err = dnsTarget(f[2], zone); err != nil {
				return r, err
			}
		}
		r.Content = strconv.FormatUint(w, 10) + " " + strconv.FormatUint(p, 10) + " " + target
	case "CAA":
		// flags tag "value"
		f := strings.SplitN(content, " ", 3)
		if len(f) != 3 || (f[0] != "0" && f[0] != "128") {
			return r, ErrDNSContent
		}
		tag := strings.ToLower(f[1])
		if tag != "issue" && tag != "issuewild" && tag != "iodef" {
			return r, ErrDNSContent
		}
		v := strings.TrimSpace(f[2])
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		if !caaValueRe.MatchString(v) {
			return r, ErrDNSContent
		}
		r.Content = f[0] + " " + tag + ` "` + v + `"`
	default:
		return r, ErrDNSType
	}
	return r, nil
}

// PDNSContent is the record's content as PowerDNS takes it: the priority in
// front for MX and SRV, TXT quoted in strings of at most 255 bytes.
func (r DNSRecord) PDNSContent() string {
	switch r.Type {
	case "MX", "SRV":
		return strconv.Itoa(*r.Priority) + " " + r.Content
	case "TXT":
		var b strings.Builder
		s := r.Content
		for first := true; first || s != ""; first = false {
			n := min(len(s), 255)
			if !first {
				b.WriteByte(' ')
			}
			b.WriteByte('"')
			for _, c := range []byte(s[:n]) {
				if c == '"' || c == '\\' {
					b.WriteByte('\\')
				}
				b.WriteByte(c)
			}
			b.WriteByte('"')
			s = s[n:]
		}
		return b.String()
	}
	return r.Content
}

// FQDN is the record's owner name, fully qualified with a trailing dot.
func (r DNSRecord) FQDN(zone string) string {
	if r.Name == "@" {
		return zone + "."
	}
	return r.Name + "." + zone + "."
}
