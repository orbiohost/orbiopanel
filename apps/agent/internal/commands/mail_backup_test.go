package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

func newMailBackupService(t *testing.T) (*Service, *fakeDocker, *[]string) {
	t.Helper()
	s, d := newBackupService(t)
	old := chownMailStore
	chownMailStore = func(*os.Root, string, int) error { return nil }
	t.Cleanup(func() { chownMailStore = old })
	calls := &[]string{}
	s.Mail = MailConfig{Dir: t.TempDir(), Root: t.TempDir(), GID: 5001, Run: func(_ context.Context, _ execsafe.Binary, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		return nil, nil
	}}
	return s, d, calls
}

func TestBackupIncludesMail(t *testing.T) {
	s, d, _ := newMailBackupService(t)
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		if spec.Cmd[2] == "backup" {
			return execResult{Stdout: []byte(`{"message_type":"summary","snapshot_id":"0123456789abcdef"}` + "\n")}, nil
		}
		return execResult{}, nil
	}
	backup := func() []string {
		t.Helper()
		d.execs = nil
		if _, err := s.BackupAccount(context.Background(), &agentv1.BackupAccountRequest{Meta: meta(), Account: ref("shop", 20010), Password: testRepoPW}); err != nil {
			t.Fatal(err)
		}
		a := resticArgs(d)
		return a[len(a)-1]
	}
	if a := backup(); slices.Contains(a, "/mail") {
		t.Errorf("an account without mail: %v", a)
	}
	if err := s.mailStore("shop", 20010); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(s.Mail.Root, "shop")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("mail folder %v %v", fi, err)
	}
	if a := backup(); !slices.Equal(a[len(a)-3:], []string{"--", "/data", "/mail"}) {
		t.Errorf("mail is not backed up: %v", a)
	}
	b, err := s.mailBind("shop", 20010, mailRead)
	if err != nil || b == nil || !b.ReadOnly || b.Target != "/mail" {
		t.Errorf("bind %v %v", b, err)
	}
	// A link in place of the folder is never mounted or followed.
	if err := os.Symlink(t.TempDir(), filepath.Join(s.Mail.Root, "evil")); err != nil {
		t.Fatal(err)
	}
	for _, m := range []mailAccess{mailRead, mailWrite} {
		if b, err := s.mailBind("evil", 20011, m); err == nil {
			t.Errorf("a link was mounted: %v", b)
		}
	}
}

func TestRestoreMailbox(t *testing.T) {
	s, d, calls := newMailBackupService(t)
	const base = "/mail/a.test/ann/Maildir"
	ls := ""
	for _, n := range []string{"cur", "new", "tmp", ".Sent", ".Sent.2026", ".Restored-11111111", ".&ZeVnLIqe-"} {
		ls += `{"struct_type":"node","type":"dir","name":"` + n + `","path":"` + base + "/" + n + `"}` + "\n"
	}
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		switch spec.Cmd[2] {
		case "ls":
			return execResult{Stdout: []byte(ls)}, nil
		case "restore":
			// Two messages in three folders: restic counts all five.
			dir := filepath.Join(s.Mail.Root, "shop", strings.TrimPrefix(spec.Cmd[4], "/mail/"))
			for _, f := range []string{"cur/1.M1.host:2,S", "new/2.M2.host"} {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			return execResult{Stdout: []byte(`{"message_type":"summary","files_restored":5}` + "\n")}, nil
		}
		return execResult{}, nil
	}
	req := func() *agentv1.RestoreMailboxRequest {
		return &agentv1.RestoreMailboxRequest{Meta: meta(), Account: ref("shop", 20010), Password: testRepoPW, SnapshotId: "0123456789abcdef", Domain: "a.test", Local: "ann"}
	}
	res, err := s.RestoreMailbox(context.Background(), req())
	if err != nil || res.GetFolder() != "Restored-01234567" || res.GetMessages() != 8 {
		t.Fatalf("%v %v", res, err)
	}
	var got []string
	for _, a := range resticArgs(d) {
		if a[0] == "restore" {
			got = append(got, a[2]+" <- "+a[len(a)-1])
		}
	}
	want := []string{
		base + "/.Restored-01234567 <- 0123456789abcdef:" + base,
		base + "/.Restored-01234567.Sent <- 0123456789abcdef:" + base + "/.Sent",
		base + "/.Restored-01234567.Sent.2026 <- 0123456789abcdef:" + base + "/.Sent.2026",
		base + "/.Restored-01234567.&ZeVnLIqe- <- 0123456789abcdef:" + base + "/.&ZeVnLIqe-",
	}
	if !slices.Equal(got, want) {
		t.Errorf("restores\n%s", strings.Join(got, "\n"))
	}
	if !slices.Equal(*calls, []string{"mailbox subscribe -u ann@a.test Restored-01234567 Restored-01234567.Sent Restored-01234567.Sent.2026"}) {
		t.Errorf("calls %q", *calls)
	}

	// Already restored; not in the snapshot; bad names.
	if err := os.MkdirAll(filepath.Join(s.Mail.Root, "shop/a.test/ann/Maildir/.Restored-01234567"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreMailbox(context.Background(), req()); !errors.Is(err, errRestoreExists) {
		t.Errorf("twice: %v", err)
	}
	ls = ""
	r := req()
	r.Local = "bob"
	if _, err := s.RestoreMailbox(context.Background(), r); !errors.Is(err, errMailNotInSnapshot) {
		t.Errorf("missing: %v", err)
	}
	for _, f := range []func(*agentv1.RestoreMailboxRequest){
		func(r *agentv1.RestoreMailboxRequest) { r.Local = "../eve" },
		func(r *agentv1.RestoreMailboxRequest) { r.Domain = ".." },
		func(r *agentv1.RestoreMailboxRequest) { r.SnapshotId = "latest" },
	} {
		r := req()
		f(r)
		if _, err := s.RestoreMailbox(context.Background(), r); !errors.Is(err, errInvalidBackup) {
			t.Errorf("%v: %v", r, err)
		}
	}
	s.Mail.Run = nil
	if _, err := s.RestoreMailbox(context.Background(), req()); !errors.Is(err, errMailOff) {
		t.Errorf("mail off: %v", err)
	}
}
