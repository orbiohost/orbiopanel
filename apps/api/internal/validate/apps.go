package validate

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// App input checks (PLAN §15.7). The commands are the customer's own and
// run only inside their containers, so only their shape is checked.
var (
	ErrAppName    = errors.New("invalid app name")
	ErrGitURL     = errors.New("invalid git url")
	ErrGitBranch  = errors.New("invalid git branch")
	ErrAppCommand = errors.New("invalid app command")
	ErrHealthPath = errors.New("invalid health path")
	ErrEnvName    = errors.New("invalid environment variable name")
	ErrEnvValue   = errors.New("invalid environment variable value")
)

// MaxEnvValue is the longest environment value, in bytes.
const MaxEnvValue = 8 << 10

var (
	appNameRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)
	gitPathRe   = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+/?$`)
	gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	healthRe    = regexp.MustCompile(`^/[!-~]{0,199}$`)
	envNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// EnvName checks an environment variable name: a letter or _, then
// letters, digits and _, at most 128. PORT, HOME, PATH and ORBIO_* are set
// by the panel (any case).
func EnvName(s string) (string, error) {
	u := strings.ToUpper(s)
	if !envNameRe.MatchString(s) || u == "PORT" || u == "HOME" || u == "PATH" || strings.HasPrefix(u, "ORBIO_") {
		return "", ErrEnvName
	}
	return s, nil
}

// EnvValue checks an environment value: UTF-8 without NUL, at most 8 KiB.
// It is kept exactly as given (spaces and new lines included).
func EnvValue(s string) error {
	if len(s) > MaxEnvValue || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return ErrEnvValue
	}
	return nil
}

// AppName checks an app name: 2 to 32 of a-z, 0-9 and -, starting with a
// letter and not ending with -. It names the app's containers and folder.
func AppName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !appNameRe.MatchString(s) || strings.Contains(s, "--") {
		return "", ErrAppName
	}
	return s, nil
}

// GitURL checks a repository URL: https (public repositories) or SSH
// (ssh://user@host[:port]/path or user@host:path, cloned with the app's
// deploy key). No credentials, query or fragment, a DNS host name or a
// public IP address, and a plain path. Anything Git could read as a local
// path, an option or a transport helper (file://, ext::, "-...") is
// refused. The agent checks the same rules again.
func GitURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if IsSSHGitURL(s) {
		return s, nil
	}
	if len(s) > 512 || !strings.HasPrefix(s, "https://") {
		return "", ErrGitURL
	}
	// The parser reports an empty "?" or "#" as absent, and Git reads some
	// characters its own way: refuse them in the raw text.
	for _, r := range s {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("#?@\\'\"`<>{}|^", r) || r > 0x7e {
			return "", ErrGitURL
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Opaque != "" || u.ForceQuery || u.RawPath != "" {
		return "", ErrGitURL
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return "", ErrGitURL
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !ip.IsGlobalUnicast() || ip.IsPrivate() {
			return "", ErrGitURL
		}
	} else if _, err := Domain(host); err != nil {
		return "", ErrGitURL
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || strings.HasPrefix(p, "0") {
			return "", ErrGitURL
		}
	}
	if !gitPathRe.MatchString(u.Path) || strings.Contains(u.Path, "/../") || strings.Contains(u.Path, "/./") ||
		strings.HasSuffix(u.Path, "/..") || strings.HasSuffix(u.Path, "/.") {
		return "", ErrGitURL
	}
	return s, nil
}

// GitBranch checks a branch name against the rules of git check-ref-format
// that matter here, and keeps it from looking like an option.
func GitBranch(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !gitBranchRe.MatchString(s) || strings.Contains(s, "..") || strings.Contains(s, "//") ||
		strings.Contains(s, "@{") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") ||
		strings.HasSuffix(s, ".lock") || strings.Contains(s, "/.") {
		return "", ErrGitBranch
	}
	return s, nil
}

// AppCommand checks a build, release or start command: one line of at most
// 4096 bytes without control characters, as for cron. Empty is allowed
// unless required.
func AppCommand(s string, required bool) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		if required {
			return "", ErrAppCommand
		}
		return "", nil
	}
	c, err := CronCommand(s)
	if err != nil {
		return "", ErrAppCommand
	}
	return c, nil
}

// HealthPath checks the path the health check requests: it starts with /
// and has only visible ASCII, at most 200 bytes.
func HealthPath(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "/", nil
	}
	if !healthRe.MatchString(s) {
		return "", ErrHealthPath
	}
	return s, nil
}

var (
	gitSCPRe  = regexp.MustCompile(`^([a-z][a-z0-9_-]{0,31})@([A-Za-z0-9.-]{1,253}):([A-Za-z0-9._~+-]+(/[A-Za-z0-9._~+-]+){0,9}/?)$`)
	gitUserRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	sshPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~+-]+){1,10}/?$`)
)

// IsSSHGitURL reports whether s is an SSH repository URL this panel can
// clone with a deploy key: ssh://user@host[:port]/path or user@host:path,
// with a user (usually "git"), no password, a DNS name or public IPv4
// address, and a plain path that cannot be read as an option.
func IsSSHGitURL(s string) bool {
	if len(s) > 512 || strings.Count(s, "@") != 1 {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r >= 0x7f || (r != '@' && strings.ContainsRune("#?\\'\"`<>{}|^", r)) {
			return false
		}
	}
	host, path := "", ""
	if strings.HasPrefix(s, "ssh://") {
		u, err := url.Parse(s)
		if err != nil || u.User == nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" {
			return false
		}
		if _, hasPw := u.User.Password(); hasPw || !gitUserRe.MatchString(u.User.Username()) {
			return false
		}
		if p := u.Port(); p != "" {
			if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || strings.HasPrefix(p, "0") {
				return false
			}
		}
		host, path = u.Hostname(), u.Path
		if !sshPathRe.MatchString(path) {
			return false
		}
	} else {
		m := gitSCPRe.FindStringSubmatch(s)
		if m == nil {
			return false
		}
		host, path = m[2], m[3]
	}
	if strings.HasPrefix(path, "-") || strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") ||
		strings.HasPrefix(path, "../") || path == ".." || strings.Contains(path, "/./") {
		return false
	}
	if host == "" || strings.Contains(host, ":") || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback()
	}
	_, err := Domain(host)
	return err == nil
}
