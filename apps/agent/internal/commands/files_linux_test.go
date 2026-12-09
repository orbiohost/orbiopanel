//go:build linux

package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"golang.org/x/sys/unix"
)

// fileRoot returns an accounts root holding the home "site" of uid
// 20010, gid 20011, as ensureHome makes it; every parent can be traversed.
func fileRoot(t *testing.T) (root, home string) {
	t.Helper()
	root = needRoot(t)
	if err := os.Chmod(filepath.Dir(root), 0o711); err != nil {
		t.Fatal(err)
	}
	if err := (linuxHost{}).ensureHome(root, "site", 20010, 20011); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, "site")
}

// statusField returns a field of /proc/thread-self/status or /proc/self/status.
func statusField(t *testing.T, file, field string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, field+":"); ok {
			return strings.Join(strings.Fields(v), " ")
		}
	}
	t.Fatalf("%s: no %s", file, field)
	return ""
}

func TestLinuxAsUserSwitchesOnlyItsThread(t *testing.T) {
	_, home := fileRoot(t)
	h := linuxHost{}
	procGroups := statusField(t, "/proc/self/status", "Groups")
	var uids, groups, capEff string
	err := h.asUser(20010, 20011, func() error {
		uids = statusField(t, "/proc/thread-self/status", "Uid")
		groups = statusField(t, "/proc/thread-self/status", "Groups")
		capEff = statusField(t, "/proc/thread-self/status", "CapEff")
		r, err := h.openHome(home, 20010)
		if err != nil {
			return err
		}
		defer r.Close()
		f, err := createFile(r, "made.txt", 0o644)
		if err != nil {
			return err
		}
		return f.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
	// Real, effective and saved stay root; only the file system id changes.
	if uids != "0 0 0 20010" || groups != "20011" || capEff != "0000000000000000" {
		t.Fatalf("thread: Uid %q, Groups %q, CapEff %q", uids, groups, capEff)
	}
	fi, err := os.Lstat(filepath.Join(home, "made.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if uid, gid := ownerOf(fi); uid != 20010 || gid != 20011 {
		t.Fatalf("owner = %d:%d", uid, gid)
	}
	// The rest of the process is unchanged.
	if got := statusField(t, "/proc/self/status", "Groups"); got != procGroups {
		t.Fatalf("process groups changed: %q -> %q", procGroups, got)
	}
	if got := statusField(t, "/proc/thread-self/status", "CapEff"); got == "0000000000000000" {
		t.Fatal("capabilities dropped outside asUser")
	}
}

func TestLinuxAsUserObeysPermissions(t *testing.T) {
	_, home := fileRoot(t)
	h := linuxHost{}
	if err := os.WriteFile(filepath.Join(home, "root-only"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "locked"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := h.asUser(20010, 20011, func() error {
		r, err := h.openHome(home, 20010)
		if err != nil {
			return err
		}
		defer r.Close()
		if _, err := r.ReadFile("root-only"); !errors.Is(err, os.ErrPermission) {
			t.Errorf("read root-only file: %v", err)
		}
		if err := r.WriteFile("locked/x", nil, 0o644); !errors.Is(err, os.ErrPermission) {
			t.Errorf("write into root's folder: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.asUser(0, 0, func() error { return nil }); err == nil {
		t.Fatal("asUser as root")
	}
}

func TestLinuxOpenHomeChecksOwner(t *testing.T) {
	root, home := fileRoot(t)
	h := linuxHost{}
	if _, err := h.openHome(home, 20099); !errors.Is(err, errMissing) {
		t.Fatalf("wrong owner: %v", err)
	}
	if err := os.Symlink(home, filepath.Join(root, "ln")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.openHome(filepath.Join(root, "ln"), 20010); !errors.Is(err, errMissing) {
		t.Fatalf("symlinked home: %v", err)
	}
	if _, err := h.openHome(filepath.Join(root, "none"), 20010); !errors.Is(err, errMissing) {
		t.Fatalf("missing home: %v", err)
	}
}

func TestLinuxWriteFileThroughService(t *testing.T) {
	root, home := fileRoot(t)
	etc := t.TempDir()
	if err := os.WriteFile(filepath.Join(etc, "passwd"), []byte("h_site:x:20010:20011::/x:/usr/sbin/nologin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := unix.Umask(0o077) // as the agent runs
	defer unix.Umask(old)
	s := &Service{EtcRoot: etc, Accounts: AccountConfig{Root: root, UIDMin: 20000, UIDMax: 29999}, host: linuxHost{}, fileOps: make(chan struct{}, 1)}
	ctx := context.Background()
	if _, err := s.MakeDir(ctx, &agentv1.MakeDirRequest{Meta: meta(), Account: site(), Path: "public_html"}); err != nil {
		t.Fatal(err)
	}
	res, err := s.WriteFile(ctx, &agentv1.WriteFileRequest{Meta: meta(), Account: site(), Path: "public_html/index.php", Content: []byte("<?php"), Create: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetInfo().GetMode() != 0o644 {
		t.Fatalf("mode = %o", res.GetInfo().GetMode())
	}
	for _, p := range []string{"public_html", "public_html/index.php"} {
		fi, err := os.Lstat(filepath.Join(home, p))
		if err != nil {
			t.Fatal(err)
		}
		if uid, gid := ownerOf(fi); uid != 20010 || gid != 20011 {
			t.Fatalf("%s owner = %d:%d", p, uid, gid)
		}
	}
	if fi, _ := os.Lstat(filepath.Join(home, "public_html")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("dir mode = %v", fi.Mode())
	}
	// Files root put in the home stay out of reach.
	if err := os.WriteFile(filepath.Join(home, "root-only"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: "root-only"}, &fakeReadStream{ctx: ctx})
	wantMsg(t, err, "permission_denied")
}
