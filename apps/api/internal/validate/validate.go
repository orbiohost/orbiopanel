// Package validate holds input validators shared by the API. Every value that
// reaches the database, the agent, or an email goes through one of these.
package validate

import (
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Errors carry a stable code the frontend translates.
var (
	ErrEmail       = errors.New("invalid_email")
	ErrDisplayName = errors.New("invalid_name")
	ErrDomain      = errors.New("invalid_domain")
	ErrUsername    = errors.New("invalid_username")
	ErrLabel       = errors.New("invalid_label")
)

var (
	// Conservative ASCII email: what we can deliver to and show safely.
	emailLocalRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+/=?^_{|}~-]+(\.[A-Za-z0-9!#$%&'*+/=?^_{|}~-]+)*$`)
	labelRe      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	usernameRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{2,31}$`)
)

// Email normalises and validates an email address. Returns the address lower-cased.
func Email(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) < 3 || len(s) > 254 || !utf8.ValidString(s) {
		return "", ErrEmail
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || strings.Contains(domain, "@") || len(local) == 0 || len(local) > 64 {
		return "", ErrEmail
	}
	if !emailLocalRe.MatchString(local) {
		return "", ErrEmail
	}
	d, err := Domain(domain)
	if err != nil {
		return "", ErrEmail
	}
	// Cross-check with the standard parser (rejects display names, comments, etc).
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Name != "" || !strings.EqualFold(addr.Address, s) {
		return "", ErrEmail
	}
	return strings.ToLower(local) + "@" + d, nil
}

// Domain validates an ASCII (or punycode) hostname with at least two labels.
// Returns it lower-cased without a trailing dot. Wildcards are not accepted here.
func Domain(s string) (string, error) {
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
	if len(s) < 3 || len(s) > 253 {
		return "", ErrDomain
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return "", ErrDomain
	}
	for _, l := range labels {
		if !labelRe.MatchString(l) {
			return "", ErrDomain
		}
	}
	tld := labels[len(labels)-1]
	if strings.Trim(tld, "0123456789") == "" { // all-numeric TLD: an IP, not a name
		return "", ErrDomain
	}
	return s, nil
}

// LinuxUsername validates a tenant Linux username: 3–32 chars, starts with a letter.
func LinuxUsername(s string) (string, error) {
	if !usernameRe.MatchString(s) {
		return "", ErrUsername
	}
	switch s {
	case "root", "daemon", "bin", "sys", "sync", "games", "man", "lp", "mail", "news", "uucp",
		"proxy", "www", "www_data", "backup", "list", "irc", "nobody", "systemd", "admin", "postgres",
		"redis", "mysql", "docker", "caddy", "ubuntu", "sshd", "orbio", "orbiopanel":
		return "", ErrUsername
	}
	if strings.HasPrefix(s, "orbio") || strings.HasPrefix(s, "systemd") {
		return "", ErrUsername
	}
	return s, nil
}

// DisplayName validates a human name: 1–100 runes, printable, no control or
// bidi-override characters (which can disguise text in the UI or emails).
func DisplayName(s string) (string, error) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 100 || !utf8.ValidString(s) {
		return "", ErrDisplayName
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || isBidiControl(r) {
			return "", ErrDisplayName
		}
	}
	return s, nil
}

// Label validates short user labels such as a passkey name (1–64 runes, printable).
func Label(s string) (string, error) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return "", ErrLabel
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || isBidiControl(r) {
			return "", ErrLabel
		}
	}
	return s, nil
}

func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C
}
