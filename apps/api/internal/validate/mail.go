package validate

import (
	"errors"
	"regexp"
	"strings"
)

// Mail addresses on this server (PLAN §17). The agent checks the same rules
// again before it writes them into the mail server's lists.

// Errors.
var (
	ErrMailLocal  = errors.New("invalid_mail_local")
	ErrMailTarget = errors.New("invalid_mail_target")
)

var (
	mailLocalRe  = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)
	mailTargetRe = regexp.MustCompile(`^[a-z0-9!#$&*+=?^_{}~][a-z0-9!#$&*+/=?^_{}~-]*(\.[a-z0-9!#$&*+/=?^_{}~-]+)*$`)
)

// MailLocal checks the part before the @ of a mailbox or alias: letters,
// digits and . _ - (a + starts a tag, so it cannot be part of a name).
func MailLocal(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !mailLocalRe.MatchString(s) || strings.Contains(s, "..") {
		return "", ErrMailLocal
	}
	return s, nil
}

// MailTarget checks an address an alias sends to.
func MailTarget(s string) (string, error) {
	a, err := Email(s)
	if err != nil {
		return "", ErrMailTarget
	}
	local, _, _ := strings.Cut(a, "@")
	if !mailTargetRe.MatchString(local) {
		return "", ErrMailTarget
	}
	return a, nil
}
