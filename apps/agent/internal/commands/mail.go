package commands

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Mail (PLAN §17). Postfix, Dovecot and Rspamd are configured once by
// deploy/mail/setup.sh; what changes are the lists written here, whole, from
// the panel's rows. The servers never read the panel's database. Every value
// is checked against a narrow pattern before it goes into a line of a file:
// none may contain a space, a colon, a comma or a line break.

// MailConfig turns the mail server on.
type MailConfig struct {
	// Dir holds the lists (root's, readable by group GID).
	Dir string
	// Root holds the mail: <account>/<domain>/<mailbox>.
	Root string
	// GID is the orbio-mail group, as the mail server knows it.
	GID int
	// Run runs one of the mail programs; nil means off.
	Run func(ctx context.Context, bin execsafe.Binary, args ...string) ([]byte, error)
	// Forget deletes what the webmail keeps of addresses ("ann@a.test", or
	// "@a.test" for a whole domain); nil means there is no webmail.
	Forget func(ctx context.Context, addrs []string) error
}

// Paths as the mail server sees them, fixed in deploy/mail.
const (
	mailStateDir  = "/etc/orbiopanel/mail"
	mailStoreRoot = "/var/vmail"
)

// Limits.
const (
	maxMailDomains  = 2000
	maxMailboxes    = 10_000
	maxMailAliases  = 10_000
	maxAliasTargets = 20
	maxMailQuotaMB  = 1 << 20
	mailTimeout     = time.Minute
	maxMailOut      = 4 << 20
)

var (
	errMailOff     = status.Error(codes.FailedPrecondition, "mail_unavailable")
	errInvalidMail = status.Error(codes.InvalidArgument, "invalid_mail_request")
	errMailFailed  = status.Error(codes.Internal, "mail_failed")
	errMailInUse   = status.Error(codes.FailedPrecondition, "mail_in_use")

	mailLocalRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)
	mailDomainRe   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	mailForeignRe  = regexp.MustCompile(`^[a-z0-9!#$&*+/=?^_{}~-]+(\.[a-z0-9!#$&*+/=?^_{}~-]+)*$`)
	mailSelectorRe = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
	mailHashRe     = regexp.MustCompile(`^\$argon2id\$v=19\$m=[0-9]{4,6},t=[0-9]{1,2},p=1\$[A-Za-z0-9+/]{16,64}\$[A-Za-z0-9+/]{32,128}$`)
)

// HostMail runs the host's mail programs (production).
func HostMail(ctx context.Context, bin execsafe.Binary, args ...string) ([]byte, error) {
	res, err := execsafe.Run(ctx, bin, args, execsafe.Options{Timeout: mailTimeout, MaxOutput: maxMailOut})
	return res.Stdout, err
}

// ContainerMail runs them in a mail container (development).
func ContainerMail(d *Docker, name string) func(ctx context.Context, bin execsafe.Binary, args ...string) ([]byte, error) {
	return func(ctx context.Context, bin execsafe.Binary, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, mailTimeout)
		defer cancel()
		res, err := d.exec(ctx, name, execSpec{User: "0:0", Cmd: append([]string{string(bin)}, args...), MaxStdout: maxMailOut, MaxStderr: 4096})
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("%s exited with %d: %s", bin, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		return res.Stdout, nil
	}
}

// WebmailForget runs deploy/webmail/forget.php in the webmail's container.
func WebmailForget(d *Docker, name string) func(ctx context.Context, addrs []string) error {
	return func(ctx context.Context, addrs []string) error {
		ctx, cancel := context.WithTimeout(ctx, mailTimeout)
		defer cancel()
		res, err := d.exec(ctx, name, execSpec{User: "33:33", Cmd: append([]string{"php", "/opt/orbiopanel/forget.php"}, addrs...), MaxStdout: 4096, MaxStderr: 4096})
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("forget.php exited with %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		return nil
	}
}

func validMailLocal(s string) bool { return mailLocalRe.MatchString(s) && !strings.Contains(s, "..") }

func validMailDomain(s string) bool { return len(s) <= 253 && mailDomainRe.MatchString(s) }

// validMailTarget accepts the address an alias sends to. Postfix gives some
// forms a meaning (|command, :include:, /file); none of them passes.
func validMailTarget(s string) bool {
	local, domain, ok := strings.Cut(s, "@")
	return ok && len(s) <= 254 && len(local) <= 64 && mailForeignRe.MatchString(local) && !strings.HasPrefix(local, "/") &&
		!strings.HasPrefix(local, "-") && validMailDomain(domain)
}

// checkDKIMKey re-encodes an RSA key of 2048 to 4096 bits, so that only a
// well-formed PEM block reaches the file.
func checkDKIMKey(s string) ([]byte, error) {
	b, rest := pem.Decode([]byte(s))
	if b == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errInvalidMail
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, errInvalidMail
	}
	r, ok := k.(*rsa.PrivateKey)
	if !ok || r.N.BitLen() < 2048 || r.N.BitLen() > 4096 {
		return nil, errInvalidMail
	}
	der, err := x509.MarshalPKCS8PrivateKey(r)
	if err != nil {
		return nil, errInvalidMail
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// mailLists collects the lines of every list.
type mailLists struct {
	domains, mailboxes, aliases, senders, passdb, userdb, selectors, keys []string
	files                                                                 map[string][]byte
	// owner is the account a local mailbox belongs to: an alias lets a
	// mailbox send as the alias only within one account.
	owner map[string]string
}

// renderMail checks the state and returns the files (relative to Dir).
func (s *Service) renderMail(in []*agentv1.MailDomain) (map[string][]byte, error) {
	if len(in) > maxMailDomains {
		return nil, errInvalidMail
	}
	l := &mailLists{files: map[string][]byte{}, owner: map[string]string{}}
	seen := map[string]bool{}
	for _, d := range in {
		acct, _, err := s.checkRef(d.GetAccount())
		if err != nil {
			return nil, err
		}
		if !validMailDomain(d.GetName()) || seen[d.GetName()] {
			return nil, errInvalidMail
		}
		seen[d.GetName()] = true
		for _, m := range d.GetMailboxes() {
			addr := m.GetLocal() + "@" + d.GetName()
			if !validMailLocal(m.GetLocal()) || l.owner[addr] != "" {
				return nil, errInvalidMail
			}
			l.owner[addr] = acct
		}
	}
	if len(l.owner) > maxMailboxes {
		return nil, errInvalidMail
	}
	for _, d := range in {
		if err := l.addDomain(d); err != nil {
			return nil, err
		}
	}
	if len(l.aliases) > maxMailAliases+maxMailboxes {
		return nil, errInvalidMail
	}
	for name, lines := range map[string][]string{
		"postfix/domains": l.domains, "postfix/mailboxes": l.mailboxes, "postfix/aliases": l.aliases, "postfix/senders": l.senders,
		"dovecot/passdb": l.passdb, "dovecot/userdb": l.userdb,
		"rspamd/senders.map": l.senders, "rspamd/selectors.map": l.selectors, "rspamd/keys.map": l.keys,
	} {
		slices.Sort(lines)
		var b strings.Builder
		for _, x := range lines {
			b.WriteString(x + "\n")
		}
		l.files[name] = []byte(b.String())
	}
	return l.files, nil
}

func (l *mailLists) addDomain(d *agentv1.MailDomain) error {
	acct, uid, name := d.GetAccount().GetName(), d.GetAccount().GetUid(), d.GetName()
	l.domains = append(l.domains, name+" OK")
	if d.GetDkimPrivateKey() != "" {
		key, err := checkDKIMKey(d.GetDkimPrivateKey())
		if err != nil || !mailSelectorRe.MatchString(d.GetDkimSelector()) {
			return errInvalidMail
		}
		file := "rspamd/dkim/" + name + "." + d.GetDkimSelector() + ".key"
		l.files[file] = key
		l.selectors = append(l.selectors, name+" "+d.GetDkimSelector())
		l.keys = append(l.keys, name+" "+mailStateDir+"/"+file)
	}
	sendAs := map[string][]string{} // address -> mailboxes
	alias := map[string]bool{}
	for _, a := range d.GetAliases() {
		if (a.GetLocal() != "*" && !validMailLocal(a.GetLocal())) || alias[a.GetLocal()] ||
			len(a.GetDestinations()) == 0 || len(a.GetDestinations()) > maxAliasTargets {
			return errInvalidMail
		}
		alias[a.GetLocal()] = true
		addr := a.GetLocal() + "@" + name
		if a.GetLocal() == "*" {
			addr = "@" + name
		}
		for _, t := range a.GetDestinations() {
			if !validMailTarget(t) {
				return errInvalidMail
			}
			if a.GetLocal() != "*" && l.owner[t] == acct {
				sendAs[addr] = append(sendAs[addr], t)
			}
		}
		l.aliases = append(l.aliases, addr+" "+strings.Join(a.GetDestinations(), ","))
	}
	for _, m := range d.GetMailboxes() {
		addr := m.GetLocal() + "@" + name
		if !mailHashRe.MatchString(m.GetPasswordHash()) || m.GetQuotaMb() == 0 || m.GetQuotaMb() > maxMailQuotaMB {
			return errInvalidMail
		}
		l.mailboxes = append(l.mailboxes, addr+" OK")
		sendAs[addr] = append(sendAs[addr], addr)
		if alias["*"] && !alias[m.GetLocal()] {
			// Postfix asks the catch-all before the mailbox list.
			l.aliases = append(l.aliases, addr+" "+addr)
		}
		l.userdb = append(l.userdb, fmt.Sprintf("%s::%d:%d::%s/%s/%s/%s::userdb_quota_rule=*:storage=%dM", addr, uid, uid, mailStoreRoot, acct, name, m.GetLocal(), m.GetQuotaMb()))
		if m.GetLogin() {
			l.passdb = append(l.passdb, addr+":"+m.GetPasswordHash())
		}
	}
	for addr, boxes := range sendAs {
		slices.Sort(boxes)
		l.senders = append(l.senders, addr+" "+strings.Join(slices.Compact(boxes), ","))
	}
	return nil
}

// signedOut lists the mailboxes whose line in the old passdb is gone or
// different in the new one.
func signedOut(old, now []byte) []string {
	keep := map[string]bool{}
	for l := range strings.SplitSeq(string(now), "\n") {
		keep[l] = true
	}
	var out []string
	for l := range strings.SplitSeq(string(old), "\n") {
		if addr, _, ok := strings.Cut(l, ":"); ok && !keep[l] {
			if local, domain, ok := strings.Cut(addr, "@"); ok && validMailLocal(local) && validMailDomain(domain) {
				out = append(out, addr)
			}
		}
	}
	return out
}

// chownMail is (*os.Root).Lchown; tests replace it (they do not run as root).
var chownMail = func(r *os.Root, name string, gid int) error { return r.Lchown(name, 0, gid) }

func (s *Service) mailDir(r *os.Root, name string) error {
	if err := r.Mkdir(name, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := chownMail(r, name, s.Mail.GID); err != nil {
		return err
	}
	return r.Chmod(name, 0o750)
}

// writeMailFile replaces one list atomically: root's, readable by the mail
// server's group.
func (s *Service) writeMailFile(r *os.Root, name string, content []byte) error {
	tmp := name + ".new"
	if err := r.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = chownMail(r, tmp, s.Mail.GID)
	}
	if err == nil {
		err = r.Chmod(tmp, 0o640)
	}
	if err != nil {
		_ = r.Remove(tmp)
		return err
	}
	return r.Rename(tmp, name)
}

// MailApply replaces the mail server's lists.
func (s *Service) MailApply(ctx context.Context, req *agentv1.MailApplyRequest) (*agentv1.MailApplyResponse, error) {
	if s.Mail.Run == nil {
		return nil, errMailOff
	}
	files, err := s.renderMail(req.GetDomains())
	if err != nil {
		return nil, err
	}
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	// Each account's mail belongs to its own uid (the mail server works in
	// it as that uid), so accounts are apart here as they are in /srv.
	for _, d := range req.GetDomains() {
		if err := s.mailStore(d.GetAccount().GetName(), d.GetAccount().GetUid()); err != nil {
			slog.Error("mail.store", "account", d.GetAccount().GetName(), "err", err)
			return nil, errMailFailed
		}
	}
	changed, out, err := s.writeMail(files)
	if err != nil {
		slog.Error("mail.write", "err", err)
		s.mailLoaded = false
		return nil, errMailFailed
	}
	if !changed && s.mailLoaded {
		return &agentv1.MailApplyResponse{}, nil
	}
	s.mailLoaded = false
	// Dovecot sees a changed passwd-file by itself, so sign-outs do not wait
	// for the reloads. Kicking fails when there is no session, which is fine.
	for _, addr := range out {
		_, _ = s.Mail.Run(ctx, execsafe.Doveadm, "kick", addr)
	}
	for _, c := range []struct {
		bin  execsafe.Binary
		args []string
	}{{execsafe.Postfix, []string{"reload"}}, {execsafe.Rspamadm, []string{"control", "reload"}}} {
		if _, err := s.Mail.Run(ctx, c.bin, c.args...); err != nil {
			slog.Error("mail.reload", "bin", string(c.bin), "err", err)
			return nil, errMailFailed
		}
	}
	s.mailLoaded = true
	return &agentv1.MailApplyResponse{Changed: changed}, nil
}

// mailFileOrder puts mailboxes before the lists that route mail to them and
// keys before the maps that name them.
func mailFileOrder(a, b string) int {
	rank := func(n string) int {
		switch {
		case strings.HasPrefix(n, "dovecot/"):
			return 0
		case strings.HasPrefix(n, "rspamd/dkim/"):
			return 1
		}
		return 2
	}
	if c := rank(a) - rank(b); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// writeMail writes what differs and removes keys no longer used. It returns
// the mailboxes to sign out.
func (s *Service) writeMail(files map[string][]byte) (bool, []string, error) {
	if err := os.MkdirAll(s.Mail.Dir, 0o750); err != nil {
		return false, nil, err
	}
	r, err := os.OpenRoot(s.Mail.Dir)
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = r.Close() }()
	for _, d := range []string{".", "postfix", "dovecot", "rspamd", "rspamd/dkim"} {
		if err := s.mailDir(r, d); err != nil {
			return false, nil, err
		}
	}
	oldPass, err := r.ReadFile("dovecot/passdb")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, nil, err
	}
	changed := false
	for _, name := range slices.SortedFunc(maps.Keys(files), mailFileOrder) {
		if old, err := r.ReadFile(name); err == nil && bytes.Equal(old, files[name]) {
			continue
		}
		if err := s.writeMailFile(r, name, files[name]); err != nil {
			return changed, nil, err
		}
		changed = true
	}
	keys, err := fs.ReadDir(r.FS(), "rspamd/dkim")
	if err != nil {
		return changed, nil, err
	}
	for _, k := range keys {
		if _, ok := files["rspamd/dkim/"+k.Name()]; !ok {
			if err := r.RemoveAll("rspamd/dkim/" + k.Name()); err != nil {
				return changed, nil, err
			}
			changed = true
		}
	}
	return changed, signedOut(oldPass, files["dovecot/passdb"]), nil
}

// MailRemoveData deletes stored mail.
func (s *Service) MailRemoveData(ctx context.Context, req *agentv1.MailRemoveDataRequest) (*agentv1.MailRemoveDataResponse, error) {
	if s.Mail.Run == nil {
		return nil, errMailOff
	}
	acct, _, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	rel := acct
	if d := req.GetDomain(); d != "" {
		if !validMailDomain(d) {
			return nil, errInvalidMail
		}
		rel += "/" + d
	}
	if l := req.GetLocal(); l != "" {
		if !validMailLocal(l) || req.GetDomain() == "" {
			return nil, errInvalidMail
		}
		rel += "/" + l
	}
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	users, err := os.ReadFile(path.Join(s.Mail.Dir, "dovecot/userdb"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errMailFailed
	}
	for l := range strings.SplitSeq(string(users), "\n") {
		if f := strings.Split(l, ":"); len(f) > 5 && strings.HasPrefix(f[5]+"/", mailStoreRoot+"/"+rel+"/") {
			return nil, errMailInUse
		}
	}
	r, err := os.OpenRoot(s.Mail.Root)
	if err != nil {
		slog.Error("mail.remove", "err", err)
		return nil, errMailFailed
	}
	defer func() { _ = r.Close() }()
	// Before the mail, so that a failed call can simply be repeated.
	if err := s.forgetWebmail(ctx, r, rel, string(users)); err != nil {
		slog.Error("mail.webmail_forget", "err", err)
		return nil, errMailFailed
	}
	if _, err := r.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
		return &agentv1.MailRemoveDataResponse{}, nil
	}
	if err := r.RemoveAll(rel); err != nil {
		slog.Error("mail.remove", "err", err)
		return nil, errMailFailed
	}
	return &agentv1.MailRemoveDataResponse{Removed: true}, nil
}

// forgetWebmail removes the webmail's contacts and settings of the mailboxes
// under rel (<account>[/<domain>[/<mailbox>]]), so that the next owner of an
// address does not get them. Addresses that have a mailbox now are left alone:
// two accounts may claim a domain until one of them proves it.
func (s *Service) forgetWebmail(ctx context.Context, r *os.Root, rel, users string) error {
	if s.Mail.Forget == nil {
		return nil
	}
	p := strings.Split(rel, "/")
	var addrs []string
	switch len(p) {
	case 3:
		addrs = []string{p[2] + "@" + p[1]}
	case 2:
		addrs = []string{"@" + p[1]}
	default:
		ds, err := fs.ReadDir(r.FS(), rel)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for _, d := range ds {
			if validMailDomain(d.Name()) {
				addrs = append(addrs, "@"+d.Name())
			}
		}
	}
	addrs = slices.DeleteFunc(addrs, func(a string) bool {
		for l := range strings.SplitSeq(users, "\n") {
			if u, _, _ := strings.Cut(l, ":"); u == a || a[0] == '@' && strings.HasSuffix(u, a) {
				return true
			}
		}
		return false
	})
	if len(addrs) == 0 {
		return nil
	}
	return s.Mail.Forget(ctx, addrs)
}

// MailUsage reads every mailbox's quota use from Dovecot.
func (s *Service) MailUsage(ctx context.Context, _ *agentv1.MailUsageRequest) (*agentv1.MailUsageResponse, error) {
	if s.Mail.Run == nil {
		return nil, errMailOff
	}
	out, err := s.Mail.Run(ctx, execsafe.Doveadm, "-f", "tab", "quota", "get", "-A")
	if err != nil {
		slog.Warn("mail.usage", "err", err)
		return nil, errMailFailed
	}
	return &agentv1.MailUsageResponse{Mailboxes: ParseMailUsage(out)}, nil
}

// ParseMailUsage reads `doveadm -f tab quota get -A`: user, quota name, type,
// value (KiB for STORAGE), limit, percent.
func ParseMailUsage(out []byte) []*agentv1.MailboxUsage {
	by := map[string]*agentv1.MailboxUsage{}
	for l := range strings.SplitSeq(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 4 || (f[2] != "STORAGE" && f[2] != "MESSAGE") {
			continue
		}
		local, domain, _ := strings.Cut(f[0], "@")
		n, err := strconv.ParseUint(f[3], 10, 53)
		if err != nil || !validMailLocal(local) || !validMailDomain(domain) {
			continue
		}
		u := by[f[0]]
		if u == nil {
			u = &agentv1.MailboxUsage{Address: f[0]}
			by[f[0]] = u
		}
		if f[2] == "STORAGE" {
			u.Bytes = n << 10
		} else {
			u.Messages = n
		}
	}
	res := slices.Collect(maps.Values(by))
	slices.SortFunc(res, func(a, b *agentv1.MailboxUsage) int { return strings.Compare(a.Address, b.Address) })
	return res
}
