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

// rootFileService returns a service over a real accounts root holding the
// homes of "site" (20010:20011) and "other" (20020:20021), with the umask
// the agent runs with.
func rootFileService(t *testing.T) (s *Service, root string) {
	t.Helper()
	root, _ = fileRoot(t)
	if err := (linuxHost{}).ensureHome(root, "other", 20020, 20021); err != nil {
		t.Fatal(err)
	}
	etc := t.TempDir()
	passwd := "h_site:x:20010:20011::/x:/usr/sbin/nologin\nh_other:x:20020:20021::/x:/usr/sbin/nologin\n"
	if err := os.WriteFile(filepath.Join(etc, "passwd"), []byte(passwd), 0o600); err != nil {
		t.Fatal(err)
	}
	old := unix.Umask(0o077)
	t.Cleanup(func() { unix.Umask(old) })
	return &Service{EtcRoot: etc, Accounts: AccountConfig{Root: root, UIDMin: 20000, UIDMax: 29999}, host: linuxHost{}, fileOps: make(chan struct{}, 1)}, root
}

// Every file command, through the service as root: what it creates belongs
// to the account, with standard modes, however the agent's umask is set.
func TestLinuxFileCommandsAsAccount(t *testing.T) {
	s, root := rootFileService(t)
	home := filepath.Join(root, "site")
	ctx := context.Background()
	acc := site()

	_, err := s.MakeDir(ctx, &agentv1.MakeDirRequest{Meta: meta(), Account: acc, Path: "public_html"})
	must(t, err)
	_, err = s.WriteFile(ctx, &agentv1.WriteFileRequest{Meta: meta(), Account: acc, Path: "public_html/index.php", Content: []byte("<?php echo 1;"), Create: true})
	must(t, err)
	_, err = s.UploadChunk(ctx, &agentv1.UploadChunkRequest{Meta: meta(), Account: acc, UploadId: upID, Offset: 0, Data: []byte("uploaded")})
	must(t, err)
	_, err = s.FinishUpload(ctx, &agentv1.FinishUploadRequest{Meta: meta(), Account: acc, UploadId: upID, Path: "public_html/up.bin", Size: 8})
	must(t, err)
	_, err = s.MovePath(ctx, &agentv1.MovePathRequest{Meta: meta(), Account: acc, From: "public_html/up.bin", To: "public_html/data.bin"})
	must(t, err)
	_, err = s.ChmodPath(ctx, &agentv1.ChmodPathRequest{Meta: meta(), Account: acc, Path: "public_html/data.bin", Mode: 0o600})
	must(t, err)
	_, err = s.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: meta(), Account: acc, Paths: []string{"public_html"}, Dest: "site.zip"})
	must(t, err)
	_, err = s.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: meta(), Account: acc, Path: "site.zip", Dest: "unzipped"})
	must(t, err)

	want := map[string]os.FileMode{
		"public_html":                    0o755,
		"public_html/index.php":          0o644,
		"public_html/data.bin":           0o600,
		"site.zip":                       0o644,
		"unzipped":                       0o755,
		"unzipped/public_html":           0o755,
		"unzipped/public_html/index.php": 0o644,
		"unzipped/public_html/data.bin":  0o644,
	}
	for p, mode := range want {
		fi, err := os.Lstat(filepath.Join(home, p))
		if err != nil {
			t.Fatal(err)
		}
		if uid, gid := ownerOf(fi); uid != 20010 || gid != 20011 {
			t.Errorf("%s owner = %d:%d", p, uid, gid)
		}
		if fi.Mode().Perm() != mode {
			t.Errorf("%s mode = %v, want %v", p, fi.Mode().Perm(), mode)
		}
	}
	list, err := s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: acc, Path: "public_html"})
	must(t, err)
	if n := len(list.GetEntries()); n != 2 {
		t.Fatalf("listed %d entries", n)
	}

	// Trash and restore keep the owner; the trash belongs to the account.
	tr, err := s.TrashPaths(ctx, &agentv1.TrashPathsRequest{Meta: meta(), Account: acc, Paths: []string{"site.zip"}})
	must(t, err)
	fi, err := os.Lstat(filepath.Join(home, "trash"))
	must(t, err)
	if uid, _ := ownerOf(fi); uid != 20010 {
		t.Fatalf("trash owner = %d", uid)
	}
	_, err = s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: acc, Id: tr.GetIds()[0]})
	must(t, err)
	if fi, err := os.Lstat(filepath.Join(home, "site.zip")); err != nil {
		t.Fatal(err)
	} else if uid, _ := ownerOf(fi); uid != 20010 {
		t.Fatalf("restored owner = %d", uid)
	}
}

// One account cannot reach another's files: not through a link it plants
// (os.Root refuses), and not by path either (the kernel refuses: homes are
// 0710 and owned by the account's own group).
func TestLinuxFilesCannotReachAnotherAccount(t *testing.T) {
	s, root := rootFileService(t)
	ctx := context.Background()
	other := filepath.Join(root, "other")
	if err := os.WriteFile(filepath.Join(other, "secret.txt"), []byte("other's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(filepath.Join(other, "secret.txt"), 20020, 20021); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "site")
	for name, target := range map[string]string{"abs": filepath.Join(other, "secret.txt"), "rel": "../other/secret.txt", "dir": "../other"} {
		if err := os.Symlink(target, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
		if err := os.Lchown(filepath.Join(home, name), 20010, 20011); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"abs", "rel", "dir/secret.txt"} {
		err := s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: p}, &fakeReadStream{ctx: ctx})
		if err == nil {
			t.Errorf("read %s through a link: no error", p)
		}
		if _, err := s.WriteFile(ctx, &agentv1.WriteFileRequest{Meta: meta(), Account: site(), Path: p, Content: []byte("x")}); err == nil {
			t.Errorf("write %s through a link: no error", p)
		}
	}
	if _, err := s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: "dir"}); err == nil {
		t.Error("listed another home through a link")
	}
	if _, err := s.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: meta(), Account: site(), Paths: []string{"dir"}, Dest: "x.zip"}); err == nil {
		if b, _ := os.ReadFile(filepath.Join(home, "x.zip")); strings.Contains(string(b), "secret.txt") {
			t.Error("zipped another home through a link")
		}
	}
	// The kernel itself refuses the path, even without the agent's checks.
	h := linuxHost{}
	err := h.asUser(20010, 20011, func() error {
		_, err := os.ReadFile(filepath.Join(other, "secret.txt"))
		return err
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("direct read as another account: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(other, "secret.txt")); string(b) != "other's" {
		t.Fatalf("other's file changed: %q", b)
	}
}
