package validate

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Zone import (PLAN P3-D2, Phase 3 step 2): a BIND-format zone file is
// parsed into typed records, each checked by CheckDNSRecord exactly as if it
// had been typed into the panel. The text itself is never stored or passed
// on. $INCLUDE and $GENERATE are refused; SOA and the apex NS are the
// panel's own and are skipped, as are types the panel does not manage.

// Zone import limits.
const (
	ZoneFileMaxBytes = 1 << 20
	zoneFileMaxLines = 50_000
)

// Zone import problem codes (besides the record errors of CheckDNSRecord).
const (
	ZoneSyntax    = "dns_import_syntax"    // unbalanced brackets or quotes, missing fields
	ZoneDirective = "dns_import_directive" // $INCLUDE, $GENERATE or an unknown $ line
	ZoneManaged   = "dns_import_managed"   // SOA or apex NS: the panel makes these
	ZoneType      = "dns_import_type"      // a type the panel does not manage
	ZoneClass     = "dns_import_class"     // a class other than IN
	ZoneDuplicate = "dns_import_duplicate" // the same name, type and value again
)

// ZoneRecord is a checked record and the line it starts on.
type ZoneRecord struct {
	Line int
	DNSRecord
}

// ZoneProblem is a line that was skipped or is wrong, with a problem code.
type ZoneProblem struct {
	Line int
	Code string
}

// ZoneFile is a parsed zone file. Records are the ones to import; Skipped
// lines are harmless; any Errors mean the file must not be imported.
type ZoneFile struct {
	Records []ZoneRecord
	Skipped []ZoneProblem
	Errors  []ZoneProblem
}

type ztok struct {
	s      string
	quoted bool
}

type zentry struct {
	line  int
	blank bool // started with white space: the previous owner name
	toks  []ztok
}

var errZoneSyntax = errors.New(ZoneSyntax)

// lexZone splits zone text into entries: one per line, or across lines in
// brackets. Comments (;) are dropped; quoted strings keep their escapes.
func lexZone(text string) ([]zentry, int, error) {
	var (
		out    []zentry
		cur    zentry
		tok    strings.Builder
		inTok  bool
		quoted bool
		depth  int
		line   = 1
	)
	flush := func() {
		if inTok {
			cur.toks = append(cur.toks, ztok{s: tok.String()})
		}
		tok.Reset()
		inTok = false
	}
	startOfLine := true
	for i := 0; i < len(text); i++ {
		c := text[i]
		if startOfLine && depth == 0 {
			cur = zentry{line: line, blank: c == ' ' || c == '\t'}
			startOfLine = false
		}
		switch {
		case quoted:
			switch c {
			case '\\':
				if i+1 >= len(text) {
					return nil, line, errZoneSyntax
				}
				tok.WriteByte(c)
				i++
				tok.WriteByte(text[i])
			case '"':
				cur.toks = append(cur.toks, ztok{s: tok.String(), quoted: true})
				tok.Reset()
				quoted = false
			case '\n':
				return nil, line, errZoneSyntax
			default:
				tok.WriteByte(c)
			}
			continue
		case c == '"':
			flush()
			quoted = true
		case c == ';':
			flush()
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		case c == '(':
			flush()
			depth++
		case c == ')':
			flush()
			if depth--; depth < 0 {
				return nil, line, errZoneSyntax
			}
		case c == '\n':
			flush()
			if depth == 0 {
				if len(cur.toks) > 0 {
					out = append(out, cur)
				}
				cur, startOfLine = zentry{}, true
			}
			if line++; line > zoneFileMaxLines {
				return nil, line, errZoneSyntax
			}
		case c == ' ' || c == '\t' || c == '\r':
			flush()
		case c == '\\' && i+1 < len(text):
			tok.WriteByte(c)
			i++
			tok.WriteByte(text[i])
			inTok = true
		default:
			tok.WriteByte(c)
			inTok = true
		}
	}
	if quoted || depth != 0 {
		return nil, line, errZoneSyntax
	}
	flush()
	if len(cur.toks) > 0 {
		out = append(out, cur)
	}
	return out, 0, nil
}

// unescape decodes \X and \DDD in a character string.
func unescape(s string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			return "", false
		}
		if i+3 < len(s) && isDigit(s[i+1]) && isDigit(s[i+2]) && isDigit(s[i+3]) {
			n, _ := strconv.Atoi(s[i+1 : i+4])
			if n > 255 {
				return "", false
			}
			b.WriteByte(byte(n)) // #nosec G115 -- checked to be 0..255
			i += 3
			continue
		}
		b.WriteByte(s[i+1])
		i++
	}
	return b.String(), true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// zoneTTL reads a TTL: seconds, or BIND units (1h30m, 2d, 1w).
func zoneTTL(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n, n >= 0
	}
	total, num, digits := 0, 0, 0
	for _, c := range strings.ToLower(s) {
		if c >= '0' && c <= '9' {
			num = num*10 + int(c-'0')
			if digits++; digits > 9 {
				return 0, false
			}
			continue
		}
		mul := map[rune]int{'s': 1, 'm': 60, 'h': 3600, 'd': 86400, 'w': 604800}[c]
		if mul == 0 || digits == 0 {
			return 0, false
		}
		total += num * mul
		num, digits = 0, 0
	}
	if digits != 0 {
		return 0, false
	}
	return total, true
}

func isClass(s string) bool {
	switch strings.ToUpper(s) {
	case "IN", "CH", "HS", "CS":
		return true
	}
	return false
}

// absName makes a name in a zone file absolute (lower case, with a dot).
func absName(n, origin string) string {
	n = strings.ToLower(n)
	switch {
	case n == "@":
		return origin + "."
	case strings.HasSuffix(n, "."):
		return n
	}
	return n + "." + origin + "."
}

// ParseZoneFile parses BIND-format text for a zone (lower case, no dot).
func ParseZoneFile(zone, text string) ZoneFile {
	var zf ZoneFile
	entries, line, err := lexZone(text)
	if err != nil {
		zf.Errors = append(zf.Errors, ZoneProblem{Line: line, Code: ZoneSyntax})
		return zf
	}
	origin, owner, defTTL := zone, "", DNSDefaultTTL
	seen := map[string]bool{}
	bad := func(e zentry, code string) { zf.Errors = append(zf.Errors, ZoneProblem{Line: e.line, Code: code}) }
	skip := func(e zentry, code string) { zf.Skipped = append(zf.Skipped, ZoneProblem{Line: e.line, Code: code}) }
	for _, e := range entries {
		t := e.toks
		if !e.blank && !t[0].quoted && strings.HasPrefix(t[0].s, "$") {
			switch strings.ToUpper(t[0].s) {
			case "$ORIGIN":
				if len(t) != 2 {
					bad(e, ZoneSyntax)
					continue
				}
				o := strings.TrimSuffix(absName(t[1].s, origin), ".")
				if o != zone && !strings.HasSuffix(o, "."+zone) {
					bad(e, ErrDNSName.Error())
					continue
				}
				origin = o
			case "$TTL":
				n, ok := 0, len(t) == 2
				if ok {
					n, ok = zoneTTL(t[1].s)
				}
				if !ok {
					bad(e, ErrDNSTTL.Error())
					continue
				}
				defTTL = n
			default:
				bad(e, ZoneDirective)
			}
			continue
		}
		if !e.blank {
			owner, t = absName(t[0].s, origin), t[1:]
		} else if owner == "" {
			bad(e, ZoneSyntax)
			continue
		}
		ttl, class := -1, ""
		for range 2 { // [TTL] [class] in either order
			if len(t) == 0 {
				break
			}
			if n, ok := zoneTTL(t[0].s); ok && ttl < 0 {
				ttl, t = n, t[1:]
			} else if isClass(t[0].s) && class == "" {
				class, t = strings.ToUpper(t[0].s), t[1:]
			} else {
				break
			}
		}
		if len(t) == 0 {
			bad(e, ZoneSyntax)
			continue
		}
		typ, rdata := strings.ToUpper(t[0].s), t[1:]
		if ttl < 0 {
			ttl = defTTL
		}
		ttl = max(DNSMinTTL, min(DNSMaxTTL, ttl))
		switch {
		case class != "" && class != "IN":
			skip(e, ZoneClass)
			continue
		case typ == "SOA" || (typ == "NS" && owner == zone+"."):
			skip(e, ZoneManaged)
			continue
		case !slices.Contains(DNSTypes, typ):
			skip(e, ZoneType)
			continue
		}
		content, prio, ok := zoneRData(typ, rdata, origin)
		if !ok {
			bad(e, ZoneSyntax)
			continue
		}
		r, err := CheckDNSRecord(zone, owner, typ, content, ttl, prio)
		if err != nil {
			code := err.Error()
			if !strings.HasPrefix(code, "invalid_dns_") && !strings.HasPrefix(code, "dns_") {
				code = ErrDNSContent.Error()
			}
			bad(e, code)
			continue
		}
		key := r.Name + "/" + r.Type + "/" + r.Content
		if seen[key] {
			skip(e, ZoneDuplicate)
			continue
		}
		seen[key] = true
		zf.Records = append(zf.Records, ZoneRecord{Line: e.line, DNSRecord: r})
	}
	return zf
}

// zoneRData turns a record's data fields into the panel's content and
// priority, making relative host names absolute against the origin.
func zoneRData(typ string, f []ztok, origin string) (string, *int, bool) {
	host := func(s string) string {
		if s == "." {
			return "."
		}
		return absName(s, origin)
	}
	prio := func(s string) (*int, bool) {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 65535 {
			return nil, false
		}
		return &n, true
	}
	switch typ {
	case "A", "AAAA", "CNAME", "NS":
		if len(f) != 1 || f[0].quoted {
			return "", nil, false
		}
		if typ == "CNAME" || typ == "NS" {
			return host(f[0].s), nil, true
		}
		return f[0].s, nil, true
	case "MX":
		if len(f) != 2 {
			return "", nil, false
		}
		p, ok := prio(f[0].s)
		return host(f[1].s), p, ok
	case "SRV":
		if len(f) != 4 {
			return "", nil, false
		}
		p, ok := prio(f[0].s)
		return f[1].s + " " + f[2].s + " " + host(f[3].s), p, ok
	case "TXT":
		if len(f) == 0 {
			return "", nil, false
		}
		var b strings.Builder
		for _, s := range f {
			v, ok := unescape(s.s)
			if !ok {
				return "", nil, false
			}
			b.WriteString(v)
		}
		return b.String(), nil, true
	case "CAA":
		if len(f) != 3 {
			return "", nil, false
		}
		v, ok := unescape(f[2].s)
		return f[0].s + " " + f[1].s + ` "` + v + `"`, nil, ok
	}
	return "", nil, false
}
