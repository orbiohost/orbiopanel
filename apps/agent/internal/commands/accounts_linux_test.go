//go:build linux

package commands

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// These exercise the real filesystem code and need root (CI runs them with
// sudo; locally: sudo -E go test ./apps/agent/internal/commands/ -run Linux).
func needRoot(t *testing.T) string {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLinuxEnsureHomeOwnershipAndMode(t *testing.T) {
	root := needRoot(t)
	h := linuxHost{}
	if err := h.ensureHome(root, "shop", 20010, 20011); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(root, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o710 || !fi.IsDir() {
		t.Fatalf("mode = %v", fi.Mode())
	}
	uid, gid := ownerOf(fi)
	if uid != 20010 || gid != 20011 {
		t.Fatalf("owner = %d:%d", uid, gid)
	}
	// Repair: wrong mode is put back.
	if err := os.Chmod(filepath.Join(root, "shop"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := h.ensureHome(root, "shop", 20010, 20011); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(filepath.Join(root, "shop")); fi.Mode().Perm() != 0o710 {
		t.Fatalf("mode not repaired: %v", fi.Mode())
	}
}

func TestLinuxEnsureHomeRefusesSymlink(t *testing.T) {
	root := needRoot(t)
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "shop")); err != nil {
		t.Fatal(err)
	}
	if err := (linuxHost{}).ensureHome(root, "shop", 20010, 20010); err == nil {
		t.Fatal("ensureHome followed a symlink")
	}
	fi, _ := os.Stat(target)
	if uid, _ := ownerOf(fi); uid == 20010 {
		t.Fatal("symlink target was chowned")
	}
}

func TestLinuxRefusesUnsafeRoot(t *testing.T) {
	root := needRoot(t)
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := (linuxHost{}).ensureHome(root, "shop", 20010, 20010); !errors.Is(err, errRootUnsafe) {
		t.Fatalf("err = %v, want errRootUnsafe", err)
	}
}

func TestLinuxRemoveHomeDoesNotFollowSymlinks(t *testing.T) {
	root := needRoot(t)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := linuxHost{}
	if err := h.ensureHome(root, "shop", 20010, 20010); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "shop", "escape")); err != nil {
		t.Fatal(err)
	}
	removed, err := h.removeHome(root, "shop")
	if err != nil || !removed {
		t.Fatalf("removeHome = %v, %v", removed, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("file outside the home was deleted: %v", err)
	}
	if removed, err := h.removeHome(root, "shop"); err != nil || removed {
		t.Fatalf("second removeHome = %v, %v", removed, err)
	}
}
