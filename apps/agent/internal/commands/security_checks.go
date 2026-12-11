package commands

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Host checks for the security centre's checklist (PLAN P3-D7). Read-only:
// sshd's config, update-notifier's count and the reboot flag.

const maxSSHDIncludes = 64

// SSHDSettings is what the checklist needs from sshd_config.
type SSHDSettings struct {
	Installed        bool
	PermitRootLogin  string
	PasswordAuthOK   bool
	passwordAuthSeen bool
}

// ParseSSHD reads sshd's effective global settings the way sshd does:
// the first value of a keyword wins, Include is expanded in place (sorted
// globs, relative to /etc/ssh), and parsing stops at the first Match block.
func ParseSSHD(etc string) SSHDSettings {
	main := filepath.Join(etc, "ssh", "sshd_config")
	data, err := readCapped(main)
	if err != nil {
		return SSHDSettings{}
	}
	st := SSHDSettings{Installed: true}
	budget := maxSSHDIncludes
	stop := false
	var parse func(data []byte)
	parse = func(data []byte) {
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() && !stop {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, val, _ := strings.Cut(strings.ReplaceAll(line, "=", " "), " ")
			key, val = strings.ToLower(key), strings.ToLower(strings.TrimSpace(val))
			if i := strings.IndexAny(val, " \t#"); i >= 0 && key != "include" {
				val = val[:i]
			}
			switch key {
			case "match":
				stop = true
			case "include":
				for _, pat := range strings.Fields(val) {
					if !filepath.IsAbs(pat) {
						pat = filepath.Join(etc, "ssh", pat)
					} else {
						pat = filepath.Join(etc, strings.TrimPrefix(pat, "/etc/"))
					}
					files, _ := filepath.Glob(pat)
					slices.Sort(files)
					for _, f := range files {
						if budget == 0 {
							return
						}
						budget--
						if d, err := readCapped(f); err == nil {
							parse(d)
						}
					}
				}
			case "permitrootlogin":
				if st.PermitRootLogin == "" {
					if val == "without-password" {
						val = "prohibit-password"
					}
					st.PermitRootLogin = val
				}
			case "passwordauthentication":
				if !st.passwordAuthSeen {
					st.passwordAuthSeen, st.PasswordAuthOK = true, val == "yes"
				}
			}
		}
	}
	parse(data)
	if st.PermitRootLogin == "" {
		st.PermitRootLogin = "prohibit-password" // OpenSSH's default
	}
	if !st.passwordAuthSeen {
		st.PasswordAuthOK = true // OpenSSH's default
	}
	return st
}

var (
	updatesRe  = regexp.MustCompile(`(?m)^(\d+) (?:updates?|packages?) can be (?:applied|updated)`)
	securityRe = regexp.MustCompile(`(?m)^(\d+) (?:of these updates (?:is a|are) )?(?:standard )?security updates?`)
)

// ParseUpdates reads update-notifier's message; -1 when unknown.
func ParseUpdates(data []byte) (all, security int32) {
	all, security = -1, -1
	if data == nil {
		return all, security
	}
	if m := updatesRe.FindSubmatch(data); m != nil {
		if n, err := strconv.ParseInt(string(m[1]), 10, 32); err == nil {
			all, security = int32(n), 0
		}
	} else if bytes.Contains(data, []byte("0 updates")) || len(bytes.TrimSpace(data)) == 0 {
		all, security = 0, 0
	}
	if m := securityRe.FindSubmatch(data); m != nil && all >= 0 {
		if n, err := strconv.ParseInt(string(m[1]), 10, 32); err == nil {
			security = int32(n)
		}
	}
	return all, security
}

// SecurityChecks reads the host settings for the checklist.
func (s *Service) SecurityChecks(_ context.Context, _ *agentv1.SecurityChecksRequest) (*agentv1.SecurityChecksResponse, error) {
	res := &agentv1.SecurityChecksResponse{PendingUpdates: -1, PendingSecurityUpdates: -1}
	if st := ParseSSHD(s.EtcRoot); st.Installed {
		res.SshPermitRootLogin = st.PermitRootLogin
		res.SshPasswordAuthentication = &st.PasswordAuthOK
	}
	varRoot := filepath.Join(filepath.Dir(s.EtcRoot), "var")
	if d, err := readCapped(filepath.Join(varRoot, "lib", "update-notifier", "updates-available")); err == nil {
		res.PendingUpdates, res.PendingSecurityUpdates = ParseUpdates(d)
	}
	if _, err := os.Stat(filepath.Join(varRoot, "run", "reboot-required")); err == nil {
		res.RebootRequired = true
	}
	return res, nil
}
