package commands

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
)

// AccountConfig says where hosting accounts live and which uids they use.
// The panel database allocates uids inside the same range.
type AccountConfig struct {
	Root   string // absolute; home of account "x" is Root/x
	UIDMin uint32
	UIDMax uint32
}

// DefaultAccounts is the production layout.
var DefaultAccounts = AccountConfig{Root: "/srv/orbiopanel/accounts", UIDMin: 20000, UIDMax: 59999}

// LinuxUserPrefix marks every account user, so the agent can tell its users
// apart from everything else on the server.
const LinuxUserPrefix = "h_"

const maxEtcFile = 8 << 20

var accountNameRe = regexp.MustCompile(`^[a-z][a-z0-9]{2,15}$`)

// ValidAccountName reports whether name is a valid account name.
func ValidAccountName(name string) bool { return accountNameRe.MatchString(name) }

// Stable error messages; the API maps them to user-facing errors.
var (
	errInvalidAccount = status.Error(codes.InvalidArgument, "invalid_account")
	errNotRoot        = status.Error(codes.FailedPrecondition, "agent_not_root")
	errConflict       = status.Error(codes.FailedPrecondition, "account_conflict")
	errMissing        = status.Error(codes.NotFound, "account_missing")
	errBusy           = status.Error(codes.FailedPrecondition, "account_busy")
	errRootUnsafe     = status.Error(codes.FailedPrecondition, "accounts_root_unsafe")
	errDocRootBlocked = status.Error(codes.FailedPrecondition, "doc_root_blocked")
)

// hostOps is everything account commands do to the host besides reading
// /etc. The Linux implementation is in accounts_linux.go; tests use a fake.
type hostOps interface {
	isRoot() bool
	run(ctx context.Context, bin execsafe.Binary, args []string) error
	// ensureHome creates root/name if missing and sets owner uid:gid, mode 0710.
	ensureHome(root, name string, uid, gid uint32) error
	// removeHome deletes root/name and everything in it; false if it did not exist.
	removeHome(root, name string) (bool, error)
	listHomes(root string) ([]string, error)
	// diskQuotaOn reports whether root's file system enforces user quotas.
	diskQuotaOn(root string) bool
	// setDiskLimit sets uid's quota there, in MiB; 0 removes it.
	setDiskLimit(root string, uid uint32, mb uint64) error
	// writeRuntime makes root/name (root:gid, 0750) hold exactly files
	// (paths relative to it, files root:gid 0640), replacing changed files
	// atomically and deleting stale ones under ols/vhosts.
	writeRuntime(root, name string, gid uint32, files map[string][]byte) error
	// removeRuntime deletes root/name; false if it did not exist.
	removeRuntime(root, name string) (bool, error)
	// writeCron makes root/name/cron/jobs hold exactly scripts and
	// root/name/cron/crontab hold crontab (root:gid, files 0640). New scripts
	// are written before the crontab that names them, and stale ones are
	// deleted after it. Reports whether anything changed.
	writeCron(root, name string, gid uint32, scripts map[string][]byte, crontab []byte) (bool, error)
	// ensureCron creates root/name/cron and cron/jobs, and writes crontab
	// only if there is no crontab yet.
	ensureCron(root, name string, gid uint32, crontab []byte) error
	// writeEdge makes the absolute directory dir (root:gid, 0750, its parent
	// root-owned) and dir/certs hold files the same way writeRuntime does;
	// with prune, files in certs that are not in files are deleted. Reports
	// whether anything changed.
	writeEdge(dir string, gid uint32, files map[string][]byte, prune bool) (bool, error)
	// ensureDocRoots creates each missing directory of every relative path
	// under the home root/name, owned by uid:gid (0755), and puts a starter
	// index.html into each document root it had to create. Existing folders
	// and files are left alone. Returns errDocRootBlocked when a path runs
	// into a file or a symlink.
	ensureDocRoots(root, name string, uid, gid uint32, docRoots []string) error
	// asUser runs fn on an OS thread that acts on files as uid:gid (file
	// system ids and groups of that thread only) and holds no capabilities.
	// The thread is discarded afterwards.
	asUser(uid, gid uint32, fn func() error) error
	// openHome opens the home directory as an os.Root; it must be a real
	// directory owned by uid.
	openHome(home string, uid uint32) (*os.Root, error)
}

func (s *Service) checkRef(ref *agentv1.AccountRef) (name string, uid uint32, err error) {
	if ref == nil || !ValidAccountName(ref.GetName()) {
		return "", 0, errInvalidAccount
	}
	uid = ref.GetUid()
	if uid < s.Accounts.UIDMin || uid > s.Accounts.UIDMax {
		return "", 0, errInvalidAccount
	}
	return ref.GetName(), uid, nil
}

func (s *Service) home(name string) string { return path.Join(s.Accounts.Root, name) }

// PasswdEntry is one parsed /etc/passwd line.
type PasswdEntry struct {
	Name     string
	UID, GID uint32
	Home     string
}

// ParsePasswd parses /etc/passwd content, skipping malformed lines.
func ParsePasswd(b []byte) []PasswdEntry {
	var out []PasswdEntry
	for line := range bytes.SplitSeq(b, []byte("\n")) {
		f := bytes.Split(line, []byte(":"))
		if len(f) != 7 || len(f[0]) == 0 {
			continue
		}
		uid, err1 := strconv.ParseUint(string(f[2]), 10, 32)
		gid, err2 := strconv.ParseUint(string(f[3]), 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		out = append(out, PasswdEntry{Name: string(f[0]), UID: uint32(uid), GID: uint32(gid), Home: string(f[5])})
	}
	return out
}

// ParseShadowExpiring returns the users whose account expiry field is set,
// which is how a suspended account is marked.
func ParseShadowExpiring(b []byte) map[string]bool {
	out := map[string]bool{}
	for line := range bytes.SplitSeq(b, []byte("\n")) {
		f := bytes.Split(line, []byte(":"))
		if len(f) != 9 || len(f[0]) == 0 {
			continue
		}
		if len(bytes.TrimSpace(f[7])) > 0 {
			out[string(f[0])] = true
		}
	}
	return out
}

func readEtc(p string) ([]byte, error) {
	f, err := os.Open(p) //nolint:gosec // fixed paths under the configured /etc root
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxEtcFile))
}

type passwdIndex struct {
	byName map[string]PasswdEntry
	byUID  map[uint32]PasswdEntry
}

func (s *Service) passwd() (passwdIndex, error) {
	b, err := readEtc(s.EtcRoot + "/passwd")
	if err != nil {
		return passwdIndex{}, status.Error(codes.Internal, "read passwd")
	}
	idx := passwdIndex{byName: map[string]PasswdEntry{}, byUID: map[uint32]PasswdEntry{}}
	for _, e := range ParsePasswd(b) {
		if _, dup := idx.byName[e.Name]; !dup {
			idx.byName[e.Name] = e
		}
		if _, dup := idx.byUID[e.UID]; !dup {
			idx.byUID[e.UID] = e
		}
	}
	return idx, nil
}

// EnsureAccount creates or repairs the Linux user and home of an account.
func (s *Service) EnsureAccount(ctx context.Context, req *agentv1.EnsureAccountRequest) (*agentv1.EnsureAccountResponse, error) {
	name, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	lname := LinuxUserPrefix + name
	idx, err := s.passwd()
	if err != nil {
		return nil, err
	}
	created := false
	e, ok := idx.byName[lname]
	switch {
	case ok && e.UID != uid:
		return nil, errConflict
	case !ok:
		if _, taken := idx.byUID[uid]; taken {
			return nil, errConflict
		}
		err := s.host.run(ctx, execsafe.UserAdd, []string{
			"--uid", strconv.FormatUint(uint64(uid), 10),
			"--user-group",
			"--no-create-home",
			"--home-dir", s.home(name),
			"--shell", "/usr/sbin/nologin",
			"--comment", "Orbiopanel hosting account",
			"--", lname,
		})
		if err != nil {
			return nil, status.Error(codes.Internal, "useradd failed")
		}
		created = true
		if idx, err = s.passwd(); err != nil {
			return nil, err
		}
		if e, ok = idx.byName[lname]; !ok || e.UID != uid {
			return nil, status.Error(codes.Internal, "user missing after useradd")
		}
	}
	if err := s.host.ensureHome(s.Accounts.Root, name, e.UID, e.GID); err != nil {
		if errors.Is(err, errRootUnsafe) {
			return nil, errRootUnsafe
		}
		return nil, status.Error(codes.Internal, "prepare home directory")
	}
	return &agentv1.EnsureAccountResponse{Created: created, Home: s.home(name)}, nil
}

// DeleteAccount removes the Linux user and the home directory.
func (s *Service) DeleteAccount(ctx context.Context, req *agentv1.DeleteAccountRequest) (*agentv1.DeleteAccountResponse, error) {
	name, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	lname := LinuxUserPrefix + name
	idx, err := s.passwd()
	if err != nil {
		return nil, err
	}
	removed := false
	if e, ok := idx.byName[lname]; ok {
		if e.UID != uid {
			return nil, errConflict
		}
		if err := s.host.run(ctx, execsafe.UserDel, []string{"--", lname}); err != nil {
			var ee *execsafe.ExitError
			// userdel exit status 8: the user is still logged in or has processes.
			if errors.As(err, &ee) && ee.Code == 8 {
				return nil, errBusy
			}
			return nil, status.Error(codes.Internal, "userdel failed")
		}
		removed = true
	}
	gone, err := s.host.removeHome(s.Accounts.Root, name)
	if err != nil {
		return nil, status.Error(codes.Internal, "remove home directory")
	}
	if s.diskQuotaOn() {
		_ = s.host.setDiskLimit(s.Accounts.Root, uid, 0) // uids are never used again; this only tidies up
	}
	return &agentv1.DeleteAccountResponse{Removed: removed || gone}, nil
}

// SetAccountSuspended sets or clears the Linux account expiry.
func (s *Service) SetAccountSuspended(ctx context.Context, req *agentv1.SetAccountSuspendedRequest) (*agentv1.SetAccountSuspendedResponse, error) {
	name, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	lname := LinuxUserPrefix + name
	idx, err := s.passwd()
	if err != nil {
		return nil, err
	}
	e, ok := idx.byName[lname]
	if !ok {
		return nil, errMissing
	}
	if e.UID != uid {
		return nil, errConflict
	}
	// Expiry day 1 (1970-01-02) disables the account; an empty value clears it.
	expire := ""
	if req.GetSuspended() {
		expire = "1"
	}
	if err := s.host.run(ctx, execsafe.UserMod, []string{"--expiredate", expire, "--", lname}); err != nil {
		return nil, status.Error(codes.Internal, "usermod failed")
	}
	return &agentv1.SetAccountSuspendedResponse{}, nil
}

// ListAccounts reports every account user and home directory on the host.
func (s *Service) ListAccounts(ctx context.Context, _ *agentv1.ListAccountsRequest) (*agentv1.ListAccountsResponse, error) {
	idx, err := s.passwd()
	if err != nil {
		return nil, err
	}
	locked := map[string]bool{}
	if s.host.isRoot() {
		if b, err := readEtc(s.EtcRoot + "/shadow"); err == nil {
			locked = ParseShadowExpiring(b)
		}
	}
	states := map[string]*agentv1.AccountState{}
	get := func(name string) *agentv1.AccountState {
		st, ok := states[name]
		if !ok {
			st = &agentv1.AccountState{Name: name}
			states[name] = st
		}
		return st
	}
	for lname, e := range idx.byName {
		name, ok := cutPrefix(lname)
		if !ok || e.UID < s.Accounts.UIDMin || e.UID > s.Accounts.UIDMax {
			continue
		}
		st := get(name)
		st.Uid, st.UserExists, st.Locked = e.UID, true, locked[lname]
	}
	homes, err := s.host.listHomes(s.Accounts.Root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, status.Error(codes.Internal, "list accounts root")
	}
	for _, h := range homes {
		if ValidAccountName(h) {
			get(h).HomeExists = true
		}
	}
	if s.docker != nil {
		ctrs, err := s.docker.states(ctx)
		if err != nil {
			return nil, dockerFailure(err, "list containers")
		}
		for name, state := range ctrs {
			if ValidAccountName(name) {
				get(name).ContainerState = state
			}
		}
	}
	out := &agentv1.ListAccountsResponse{Accounts: make([]*agentv1.AccountState, 0, len(states))}
	for _, st := range states {
		out.Accounts = append(out.Accounts, st)
	}
	return out, nil
}

func cutPrefix(lname string) (string, bool) {
	if len(lname) <= len(LinuxUserPrefix) || lname[:len(LinuxUserPrefix)] != LinuxUserPrefix {
		return "", false
	}
	n := lname[len(LinuxUserPrefix):]
	return n, ValidAccountName(n)
}
