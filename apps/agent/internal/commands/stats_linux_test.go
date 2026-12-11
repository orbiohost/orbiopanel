//go:build linux

package commands

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// TestLinuxDiskUsage walks a real home as the account's uid: files count
// by allocated blocks, a symlink out of the home is not followed, and a
// folder the account cannot read makes the result a lower bound.
func TestLinuxDiskUsage(t *testing.T) {
	s, root := rootFileService(t)
	home := filepath.Join(root, "site")
	write := func(rel string, n int) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
		for d := p; d != home; d = filepath.Dir(d) {
			if err := os.Lchown(d, 20010, 20011); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("public_html/a.bin", 300<<10)
	write("public_html/deep/b.bin", 200<<10)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big"), make([]byte, 4<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}
	acct := &agentv1.AccountRef{Name: "site", Uid: 20010}
	r, err := s.DiskUsage(context.Background(), &agentv1.DiskUsageRequest{Meta: meta(), Account: acct})
	if err != nil {
		t.Fatal(err)
	}
	if !r.GetComplete() || r.GetUsedBytes() < 500<<10 || r.GetUsedBytes() > 2<<20 {
		t.Fatalf("got %v", r)
	}

	// A root-owned folder the account cannot open.
	locked := filepath.Join(home, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "x"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	r2, err := s.DiskUsage(context.Background(), &agentv1.DiskUsageRequest{Meta: meta(), Account: acct})
	if err != nil {
		t.Fatal(err)
	}
	if r2.GetComplete() || r2.GetUsedBytes() > r.GetUsedBytes()+64<<10 {
		t.Fatalf("locked folder: %v", r2)
	}
}
