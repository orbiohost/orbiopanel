package commands

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
)

// fakeHost emulates useradd/userdel/usermod by editing fixture files, and
// keeps home directories in a map.
type fakeHost struct {
	t      *testing.T
	etc    string
	root   bool
	homes  map[string][2]uint32 // name -> uid, gid
	calls  []string
	runErr error
	// runtime holds what writeRuntime was given, per account.
	runtime map[string]map[string][]byte
	// docRoots holds what ensureDocRoots was given, per account.
	docRoots   map[string][]string
	docRootErr error
	// edge holds the edge directory's files after writeEdge calls.
	edge      map[string][]byte
	edgeCalls int
	// cron holds each account's cron files (writeCron, ensureCron).
	cron map[string]map[string][]byte
	// homeDir is the real directory openHome opens (file tests).
	homeDir string
	// quota turns user quotas on; quotas holds the limits set.
	quota  bool
	quotas map[uint32]uint64
}

func (f *fakeHost) isRoot() bool { return f.root }

func (f *fakeHost) diskQuotaOn(string) bool { return f.quota }

func (f *fakeHost) setDiskLimit(_ string, uid uint32, mb uint64) error {
	if f.quotas == nil {
		f.quotas = map[uint32]uint64{}
	}
	f.quotas[uid] = mb
	return nil
}

func (f *fakeHost) writeEdge(_ string, _ uint32, files map[string][]byte, prune bool) (bool, error) {
	f.edgeCalls++
	if f.edge == nil {
		f.edge = map[string][]byte{}
	}
	changed := false
	for k, v := range files {
		if string(f.edge[k]) != string(v) {
			f.edge[k] = slices.Clone(v)
			changed = true
		}
	}
	if prune {
		for k := range f.edge {
			if _, keep := files[k]; !keep && strings.HasPrefix(k, "certs/") {
				delete(f.edge, k)
				changed = true
			}
		}
	}
	return changed, nil
}

func (f *fakeHost) writeRuntime(_, name string, _ uint32, files map[string][]byte) error {
	if f.runtime == nil {
		f.runtime = map[string]map[string][]byte{}
	}
	f.runtime[name] = files
	return nil
}

func (f *fakeHost) writeCron(_, name string, _ uint32, scripts map[string][]byte, crontab []byte) (bool, error) {
	if f.cron == nil {
		f.cron = map[string]map[string][]byte{}
	}
	all := map[string][]byte{"cron/crontab": slices.Clone(crontab)}
	for k, v := range scripts {
		all[k] = slices.Clone(v)
	}
	old := f.cron[name]
	f.cron[name] = all
	if len(old) != len(all) {
		return true, nil
	}
	for k, v := range all {
		if string(old[k]) != string(v) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeHost) ensureCron(_, name string, _ uint32, crontab []byte) error {
	if f.cron == nil {
		f.cron = map[string]map[string][]byte{}
	}
	if _, ok := f.cron[name]; !ok {
		f.cron[name] = map[string][]byte{"cron/crontab": slices.Clone(crontab)}
	}
	return nil
}

func (f *fakeHost) ensureDocRoots(_, name string, _, _ uint32, roots []string) error {
	if f.docRootErr != nil {
		return f.docRootErr
	}
	if f.docRoots == nil {
		f.docRoots = map[string][]string{}
	}
	f.docRoots[name] = slices.Clone(roots)
	return nil
}

func (f *fakeHost) removeRuntime(_, name string) (bool, error) {
	_, ok := f.runtime[name]
	delete(f.runtime, name)
	return ok, nil
}

func (f *fakeHost) run(_ context.Context, bin execsafe.Binary, args []string) error {
	f.calls = append(f.calls, string(bin)+" "+strings.Join(args, " "))
	if f.runErr != nil {
		return f.runErr
	}
	// Every call must end with "--", name: the name can never be read as an option.
	if len(args) < 2 || args[len(args)-2] != "--" {
		f.t.Fatalf("%s called without -- before the name: %v", bin, args)
	}
	name := args[len(args)-1]
	pw := filepath.Join(f.etc, "passwd")
	b, _ := os.ReadFile(pw)
	switch bin {
	case execsafe.UserAdd:
		uid := args[slices.Index(args, "--uid")+1]
		home := args[slices.Index(args, "--home-dir")+1]
		b = append(b, fmt.Sprintf("%s:x:%s:%s::%s:/usr/sbin/nologin\n", name, uid, uid, home)...)
	case execsafe.UserDel:
		var keep []string
		for l := range strings.SplitSeq(string(b), "\n") {
			if l != "" && !strings.HasPrefix(l, name+":") {
				keep = append(keep, l)
			}
		}
		b = []byte(strings.Join(keep, "\n") + "\n")
	case execsafe.UserMod:
		exp := args[slices.Index(args, "--expiredate")+1]
		sh := fmt.Sprintf("%s:!:20000:0:99999:7::%s:\n", name, exp)
		if err := os.WriteFile(filepath.Join(f.etc, "shadow"), []byte(sh), 0o600); err != nil {
			f.t.Fatal(err)
		}
		return nil
	default:
		f.t.Fatalf("unexpected binary %s", bin)
	}
	return os.WriteFile(pw, b, 0o600)
}

func (f *fakeHost) ensureHome(_, name string, uid, gid uint32) error {
	f.homes[name] = [2]uint32{uid, gid}
	return nil
}

func (f *fakeHost) removeHome(_, name string) (bool, error) {
	_, ok := f.homes[name]
	delete(f.homes, name)
	return ok, nil
}

func (f *fakeHost) listHomes(string) ([]string, error) {
	out := []string{}
	for n := range f.homes {
		out = append(out, n)
	}
	return out, nil
}

const basePasswd = `root:x:0:0:root:/root:/bin/bash
www-data:x:33:33:www-data:/var/www:/usr/sbin/nologin
alice:x:20005:20005::/home/alice:/bin/bash
h_outside:x:1500:1500::/srv/x:/usr/sbin/nologin
`

func newTestService(t *testing.T) (*Service, *fakeHost) {
	t.Helper()
	etc := t.TempDir()
	if err := os.WriteFile(filepath.Join(etc, "passwd"), []byte(basePasswd), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{t: t, etc: etc, root: true, homes: map[string][2]uint32{}}
	return &Service{EtcRoot: etc, Accounts: AccountConfig{Root: "/srv/acc", UIDMin: 20000, UIDMax: 29999}, host: h}, h
}

func meta() *agentv1.RequestMeta { return &agentv1.RequestMeta{RequestId: "test"} }

func ref(name string, uid uint32) *agentv1.AccountRef {
	return &agentv1.AccountRef{Name: name, Uid: uid}
}

func wantCode(t *testing.T, err error, code codes.Code, msg string) {
	t.Helper()
	st, _ := status.FromError(err)
	if st.Code() != code || st.Message() != msg {
		t.Fatalf("err = %v, want %s %q", err, code, msg)
	}
}

func TestEnsureAccountCreatesThenIsIdempotent(t *testing.T) {
	s, h := newTestService(t)
	ctx := context.Background()
	r, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop1", 20010)})
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetCreated() || r.GetHome() != "/srv/acc/shop1" {
		t.Fatalf("got %+v", r)
	}
	if h.homes["shop1"] != [2]uint32{20010, 20010} {
		t.Fatalf("home owner = %v", h.homes["shop1"])
	}
	add := h.calls[0]
	for _, want := range []string{"--uid 20010", "--no-create-home", "--shell /usr/sbin/nologin", "-- h_shop1"} {
		if !strings.Contains(add, want) {
			t.Errorf("useradd call %q lacks %q", add, want)
		}
	}

	r, err = s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop1", 20010)})
	if err != nil || r.GetCreated() {
		t.Fatalf("second call: %+v, %v; want created=false", r, err)
	}
	if len(h.calls) != 1 {
		t.Fatalf("second call ran %v", h.calls[1:])
	}
}

func TestEnsureAccountRejects(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	cases := []struct {
		name string
		ref  *agentv1.AccountRef
		code codes.Code
		msg  string
	}{
		{"nil ref", nil, codes.InvalidArgument, "invalid_account"},
		{"uppercase", ref("Shop", 20010), codes.InvalidArgument, "invalid_account"},
		{"too short", ref("ab", 20010), codes.InvalidArgument, "invalid_account"},
		{"leading digit", ref("1shop", 20010), codes.InvalidArgument, "invalid_account"},
		{"option-like", ref("-shop", 20010), codes.InvalidArgument, "invalid_account"},
		{"traversal", ref("../etc", 20010), codes.InvalidArgument, "invalid_account"},
		{"uid below range", ref("shop", 1000), codes.InvalidArgument, "invalid_account"},
		{"uid zero", ref("shop", 0), codes.InvalidArgument, "invalid_account"},
		{"uid above range", ref("shop", 30000), codes.InvalidArgument, "invalid_account"},
		{"uid owned by someone else", ref("shop", 20005), codes.FailedPrecondition, "account_conflict"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: c.ref})
			wantCode(t, err, c.code, c.msg)
		})
	}

	if _, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop", 20011)}); err != nil {
		t.Fatal(err)
	}
	_, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop", 20012)})
	wantCode(t, err, codes.FailedPrecondition, "account_conflict")
}

func TestAccountCommandsNeedRoot(t *testing.T) {
	s, h := newTestService(t)
	h.root = false
	ctx := context.Background()
	_, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop", 20010)})
	wantCode(t, err, codes.FailedPrecondition, "agent_not_root")
	_, err = s.DeleteAccount(ctx, &agentv1.DeleteAccountRequest{Meta: meta(), Account: ref("shop", 20010)})
	wantCode(t, err, codes.FailedPrecondition, "agent_not_root")
	_, err = s.SetAccountSuspended(ctx, &agentv1.SetAccountSuspendedRequest{Meta: meta(), Account: ref("shop", 20010)})
	wantCode(t, err, codes.FailedPrecondition, "agent_not_root")
	if len(h.calls) != 0 {
		t.Fatalf("ran %v without root", h.calls)
	}
}

func TestDeleteAccount(t *testing.T) {
	s, h := newTestService(t)
	ctx := context.Background()
	if _, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil {
		t.Fatal(err)
	}
	// Wrong uid for an existing name must not delete anything.
	_, err := s.DeleteAccount(ctx, &agentv1.DeleteAccountRequest{Meta: meta(), Account: ref("shop", 20011)})
	wantCode(t, err, codes.FailedPrecondition, "account_conflict")
	if _, ok := h.homes["shop"]; !ok {
		t.Fatal("home removed despite uid mismatch")
	}

	r, err := s.DeleteAccount(ctx, &agentv1.DeleteAccountRequest{Meta: meta(), Account: ref("shop", 20010)})
	if err != nil || !r.GetRemoved() {
		t.Fatalf("delete: %+v, %v", r, err)
	}
	if _, ok := h.homes["shop"]; ok {
		t.Fatal("home not removed")
	}
	r, err = s.DeleteAccount(ctx, &agentv1.DeleteAccountRequest{Meta: meta(), Account: ref("shop", 20010)})
	if err != nil || r.GetRemoved() {
		t.Fatalf("repeat delete: %+v, %v; want removed=false", r, err)
	}
}

func TestDeleteAccountBusy(t *testing.T) {
	s, h := newTestService(t)
	ctx := context.Background()
	if _, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil {
		t.Fatal(err)
	}
	h.runErr = &execsafe.ExitError{Binary: execsafe.UserDel, Code: 8}
	_, err := s.DeleteAccount(ctx, &agentv1.DeleteAccountRequest{Meta: meta(), Account: ref("shop", 20010)})
	wantCode(t, err, codes.FailedPrecondition, "account_busy")
	if _, ok := h.homes["shop"]; !ok {
		t.Fatal("home removed although the user could not be deleted")
	}
}

func TestSuspendAndList(t *testing.T) {
	s, h := newTestService(t)
	ctx := context.Background()
	_, err := s.SetAccountSuspended(ctx, &agentv1.SetAccountSuspendedRequest{Meta: meta(), Account: ref("shop", 20010), Suspended: true})
	wantCode(t, err, codes.NotFound, "account_missing")

	if _, err := s.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil {
		t.Fatal(err)
	}
	h.homes["orphan"] = [2]uint32{0, 0}
	h.homes["Not_Valid"] = [2]uint32{0, 0}
	if _, err := s.SetAccountSuspended(ctx, &agentv1.SetAccountSuspendedRequest{Meta: meta(), Account: ref("shop", 20010), Suspended: true}); err != nil {
		t.Fatal(err)
	}
	if last := h.calls[len(h.calls)-1]; !strings.Contains(last, "--expiredate 1 -- h_shop") {
		t.Fatalf("usermod call = %q", last)
	}

	list, err := s.ListAccounts(ctx, &agentv1.ListAccountsRequest{Meta: meta()})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*agentv1.AccountState{}
	for _, a := range list.GetAccounts() {
		got[a.GetName()] = a
	}
	if len(got) != 2 {
		t.Fatalf("listed %v; want shop and orphan only (h_outside is outside the uid range)", got)
	}
	if a := got["shop"]; !a.GetUserExists() || !a.GetHomeExists() || !a.GetLocked() || a.GetUid() != 20010 {
		t.Errorf("shop = %+v", a)
	}
	if a := got["orphan"]; a.GetUserExists() || !a.GetHomeExists() {
		t.Errorf("orphan = %+v", a)
	}

	if _, err := s.SetAccountSuspended(ctx, &agentv1.SetAccountSuspendedRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil {
		t.Fatal(err)
	}
	if last := h.calls[len(h.calls)-1]; !strings.Contains(last, "--expiredate  -- h_shop") {
		t.Fatalf("resume usermod call = %q", last)
	}
}

func TestParsePasswdSkipsMalformed(t *testing.T) {
	in := "ok:x:1:2::/h:/s\nshort:x:1\nbad:x:a:2::/h:/s\n:x:1:2::/h:/s\nbig:x:99999999999:2::/h:/s\n"
	got := ParsePasswd([]byte(in))
	if len(got) != 1 || got[0].Name != "ok" || got[0].UID != 1 || got[0].GID != 2 || got[0].Home != "/h" {
		t.Fatalf("got %+v", got)
	}
}

func FuzzAccountName(f *testing.F) {
	for _, s := range []string{"shop", "a1b2c3", "../x", "-rf", "h_x", "abcdefghijklmnop", "ab\x00c"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !ValidAccountName(s) {
			return
		}
		if len(s) < 3 || len(s) > 16 || s[0] < 'a' || s[0] > 'z' {
			t.Fatalf("accepted %q", s)
		}
		for _, c := range s {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				t.Fatalf("accepted %q", s)
			}
		}
	})
}

func FuzzParsePasswd(f *testing.F) {
	f.Add([]byte(basePasswd))
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, e := range ParsePasswd(b) {
			if e.Name == "" || strings.ContainsAny(e.Name, ":\n") {
				t.Fatalf("bad entry %+v", e)
			}
		}
		_ = ParseShadowExpiring(b)
	})
}

// asUser runs fn directly: unit tests run as an ordinary user.
func (f *fakeHost) asUser(_, _ uint32, fn func() error) error { return fn() }

// openHome opens the test's home directory for the account.
func (f *fakeHost) openHome(home string, _ uint32) (*os.Root, error) {
	if f.homeDir == "" {
		return nil, errMissing
	}
	return os.OpenRoot(f.homeDir)
}

func TestSetDiskLimit(t *testing.T) {
	ctx := context.Background()
	h := &fakeHost{root: true, quota: true}
	s := &Service{Accounts: DefaultAccounts, host: h}
	set := func(uid uint32, mb uint64) (bool, error) {
		r, err := s.SetDiskLimit(ctx, &agentv1.SetDiskLimitRequest{Meta: meta(), Account: ref("shop", uid), LimitMb: mb})
		return r.GetEnforced(), err
	}
	if on, err := set(20010, 500); on || err != nil || len(h.quotas) != 0 {
		t.Fatalf("without --disk-quota: %v %v %v", on, err, h.quotas)
	}
	s.DiskQuota = true
	if on, err := set(20010, 500); !on || err != nil || h.quotas[20010] != 500 {
		t.Fatalf("%v %v %v", on, err, h.quotas)
	}
	// Never for root or anybody who is not an account.
	for _, uid := range []uint32{0, 1000, 60000} {
		if _, err := set(uid, 1); status.Code(err) != codes.InvalidArgument {
			t.Errorf("uid %d: %v", uid, err)
		}
	}
	if _, err := set(20010, maxDiskLimitMB+1); status.Code(err) != codes.InvalidArgument {
		t.Errorf("too large: %v", err)
	}
	h.quota = false
	if on, err := set(20010, 700); on || err != nil || h.quotas[20010] != 500 {
		t.Fatalf("no quotas: %v %v %v", on, err, h.quotas)
	}
	h.root = false
	if _, err := set(20010, 1); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("not root: %v", err)
	}
}
