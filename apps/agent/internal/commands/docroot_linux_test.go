//go:build linux

package commands

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Root-only, like accounts_linux_test.go.

func TestLinuxEnsureDocRootsCreatesAsAccountUser(t *testing.T) {
	root := needRoot(t)
	h := linuxHost{}
	if err := h.ensureHome(root, "shop", 20010, 20011); err != nil {
		t.Fatal(err)
	}
	if err := h.ensureDocRoots(root, "shop", 20010, 20011, []string{"sites/a.example.com/public"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"sites", "sites/a.example.com", "sites/a.example.com/public", "sites/a.example.com/public/index.html"} {
		fi, err := os.Lstat(filepath.Join(root, "shop", p))
		if err != nil {
			t.Fatal(err)
		}
		if uid, gid := ownerOf(fi); uid != 20010 || gid != 20011 {
			t.Errorf("%s owner = %d:%d, want the account", p, uid, gid)
		}
		if fi.Mode().Perm() != 0o755 && fi.IsDir() || !fi.IsDir() && fi.Mode().Perm() != 0o644 {
			t.Errorf("%s mode = %v", p, fi.Mode())
		}
	}
	// Existing content is never overwritten.
	idx := filepath.Join(root, "shop", "sites/a.example.com/public/index.html")
	if err := os.WriteFile(idx, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.ensureDocRoots(root, "shop", 20010, 20011, []string{"sites/a.example.com/public"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(idx); string(b) != "mine" {
		t.Fatalf("index.html overwritten: %q", b)
	}
}

func TestLinuxEnsureDocRootsRefusesSymlinksAndFiles(t *testing.T) {
	root := needRoot(t)
	outside := t.TempDir()
	h := linuxHost{}
	if err := h.ensureHome(root, "shop", 20010, 20011); err != nil {
		t.Fatal(err)
	}
	// The account user points "sites" at a directory outside the home.
	if err := os.Symlink(outside, filepath.Join(root, "shop", "sites")); err != nil {
		t.Fatal(err)
	}
	err := h.ensureDocRoots(root, "shop", 20010, 20011, []string{"sites/x/public"})
	if !errors.Is(err, errDocRootBlocked) {
		t.Fatalf("err = %v, want errDocRootBlocked", err)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Fatalf("created %d entries outside the home", len(ents))
	}
	// A regular file in the way is refused the same way.
	if err := os.WriteFile(filepath.Join(root, "shop", "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.ensureDocRoots(root, "shop", 20010, 20011, []string{"file/public"}); !errors.Is(err, errDocRootBlocked) {
		t.Fatalf("err = %v, want errDocRootBlocked", err)
	}
	// And the agent re-checks the path itself.
	if err := h.ensureDocRoots(root, "shop", 20010, 20011, []string{"../escape"}); !errors.Is(err, errDocRootBlocked) {
		t.Fatalf("err = %v, want errDocRootBlocked", err)
	}
}
