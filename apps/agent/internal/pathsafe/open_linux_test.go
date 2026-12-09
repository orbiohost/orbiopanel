//go:build linux

package pathsafe

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOpenBeneath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "site"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "site", "index.php"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink inside root pointing inside root: allowed.
	if err := os.Symlink("site/index.php", filepath.Join(root, "inner-link")); err != nil {
		t.Fatal(err)
	}
	// Symlink escapes: absolute and relative.
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "abs-escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../../../../"+outside+"/secret", filepath.Join(root, "rel-escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "dir-escape")); err != nil {
		t.Fatal(err)
	}

	f, err := OpenBeneath(root, "site/index.php", unix.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("regular file: %v", err)
	}
	_ = f.Close()
	f, err = OpenBeneath(root, "inner-link", unix.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("inner symlink: %v", err)
	}
	_ = f.Close()

	for _, p := range []string{"abs-escape", "rel-escape", "dir-escape/secret", "../" + filepath.Base(outside) + "/secret", "/etc/passwd"} {
		f, err := OpenBeneath(root, p, unix.O_RDONLY, 0)
		if err == nil {
			_ = f.Close()
			t.Errorf("%s: expected refusal", p)
			continue
		}
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("%s: got %v, want ErrUnsafePath", p, err)
		}
	}
}
