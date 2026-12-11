//go:build linux

package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// The kernel stops an account at its limit, whoever writes for it, and lets
// the others go on.
func TestLinuxDiskLimitIsEnforced(t *testing.T) {
	root := os.Getenv("ORBIO_TEST_QUOTA_ROOT")
	if root == "" || os.Geteuid() != 0 {
		t.Skip("needs root and a file system with quotas: make test-agent-quota")
	}
	h := linuxHost{}
	s := &Service{Accounts: AccountConfig{Root: root, UIDMin: 20000, UIDMax: 59999}, host: h, DiskQuota: true}
	if !s.diskQuotaOn() {
		t.Fatal("quotas not seen")
	}
	const uid, other = 23456, 23457
	for name, id := range map[string]uint32{"shop": uid, "blog": other} {
		if err := h.ensureHome(root, name, id, id); err != nil {
			t.Fatal(err)
		}
	}
	limit := func(mb uint64) {
		t.Helper()
		r, err := s.SetDiskLimit(context.Background(), &agentv1.SetDiskLimitRequest{Account: ref("shop", uid), LimitMb: mb})
		if err != nil || !r.GetEnforced() {
			t.Fatalf("limit %d: %v %v", mb, r, err)
		}
	}
	write := func(name string, id uint32, file string, mb int) error {
		return h.asUser(id, id, func() error {
			f, err := os.OpenFile(filepath.Join(root, name, file), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // a test's own folder
			if err != nil {
				return err
			}
			defer f.Close()
			buf := make([]byte, 1<<20)
			for range mb {
				if _, err := f.Write(buf); err != nil {
					return err
				}
			}
			return f.Sync()
		})
	}
	limit(10)
	if err := write("shop", uid, "a", 5); err != nil {
		t.Fatalf("below the limit: %v", err)
	}
	if err := write("shop", uid, "b", 10); !errors.Is(err, unix.EDQUOT) {
		t.Fatalf("above the limit: %v", err)
	}
	if err := write("blog", other, "a", 20); err != nil {
		t.Fatalf("another account: %v", err)
	}
	limit(0)
	if err := write("shop", uid, "b", 20); err != nil {
		t.Fatalf("without a limit: %v", err)
	}
}

func TestLinuxDiskLimitWithoutQuotas(t *testing.T) {
	root := needRoot(t)
	s := &Service{Accounts: AccountConfig{Root: root, UIDMin: 20000, UIDMax: 59999}, host: linuxHost{}, DiskQuota: true}
	if s.diskQuotaOn() {
		t.Skip("the temporary folder is on a file system with quotas")
	}
	r, err := s.SetDiskLimit(context.Background(), &agentv1.SetDiskLimitRequest{Account: ref("shop", 23456), LimitMb: 10})
	if err != nil || r.GetEnforced() {
		t.Fatalf("%v %v", r, err)
	}
}
