package validate

import (
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// Site errors.
var (
	ErrDocRoot = errors.New("invalid_doc_root")
)

// idnaProfile turns user input into the ASCII name DNS and the web server use:
// Unicode is mapped (case folding, width) and checked by the IDNA 2008 rules.
var idnaProfile = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.ValidateLabels(true),
	idna.StrictDomainName(true),
	idna.Transitional(false),
)

// SiteDomain validates a host name for a site. Internationalised names are
// accepted and returned in punycode (xn--...). The result also passes Domain,
// so it is lower-case ASCII with at least two labels and no wildcard.
func SiteDomain(s string) (string, error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if s == "" || len(s) > 1024 || !utf8.ValidString(s) || strings.ContainsAny(s, "*_/\\@:") {
		return "", ErrDomain
	}
	ascii, err := idnaProfile.ToASCII(s)
	if err != nil {
		return "", ErrDomain
	}
	return Domain(ascii)
}

// DisplayDomain returns the Unicode form of a stored domain for display; on
// any error it returns the name unchanged.
func DisplayDomain(ascii string) string {
	u, err := idna.Display.ToUnicode(ascii)
	if err != nil {
		return ascii
	}
	return u
}

// docRootSegRe is one folder name: no leading dot, so no ".", ".." or hidden
// folders. Matches the CHECK constraint on sites.doc_root.
var docRootSegRe = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// reservedTop are folders in an account home that the panel uses itself and
// that must never be served to the web.
var reservedTop = map[string]bool{"logs": true, "tmp": true, "trash": true}

// DocRoot validates a site's document root: a relative path inside the
// account home of at most 16 plain folder names. The agent checks the same
// (less strictly) again.
func DocRoot(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" || len(p) > 255 {
		return "", ErrDocRoot
	}
	segs := strings.Split(p, "/")
	if len(segs) > 16 || reservedTop[segs[0]] {
		return "", ErrDocRoot
	}
	for _, s := range segs {
		if !docRootSegRe.MatchString(s) {
			return "", ErrDocRoot
		}
	}
	if path.Clean(p) != p {
		return "", ErrDocRoot
	}
	return p, nil
}

// DefaultDocRoot is where a new site's files go when the user does not say.
// domain must already be valid (from SiteDomain).
func DefaultDocRoot(domain string) string { return "sites/" + domain + "/public" }
