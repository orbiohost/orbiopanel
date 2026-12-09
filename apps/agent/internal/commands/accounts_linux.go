//go:build linux

package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
)

type linuxHost struct{}

func newHost() hostOps { return linuxHost{} }

func (linuxHost) isRoot() bool { return os.Geteuid() == 0 }

func (linuxHost) run(ctx context.Context, bin execsafe.Binary, args []string) error {
	_, err := execsafe.Run(ctx, bin, args, execsafe.Options{})
	return err
}

// openRoot opens the accounts root, creating it (root-owned, 0711) if
// missing, and refuses a root that anyone but root could write to: such a
// root would let a user swap an account's directory for a symlink.
func openRoot(root string, create bool) (int, error) {
	if create {
		if err := os.MkdirAll(root, 0o711); err != nil {
			return -1, err
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if st.Uid != 0 || st.Mode&0o022 != 0 {
		unix.Close(fd)
		return -1, errRootUnsafe
	}
	return fd, nil
}

func (linuxHost) ensureHome(root, name string, uid, gid uint32) error {
	rfd, err := openRoot(root, true)
	if err != nil {
		return err
	}
	defer unix.Close(rfd)
	if err := unix.Mkdirat(rfd, name, 0o710); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	// O_NOFOLLOW: if the entry is a symlink this fails instead of following it.
	fd, err := unix.Openat(rfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Fchown(fd, int(uid), int(gid)); err != nil {
		return err
	}
	return unix.Fchmod(fd, 0o710)
}

func (linuxHost) removeHome(root, name string) (bool, error) {
	rfd, err := openRoot(root, false)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unix.Close(rfd)
	var st unix.Stat_t
	if err := unix.Fstatat(rfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, nil
		}
		return false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return true, unix.Unlinkat(rfd, name, 0)
	}
	// The root is root-owned and not writable by others (checked above), so
	// root/name cannot be replaced while we work. RemoveAll removes
	// symlinks inside the tree without following them.
	return true, os.RemoveAll(filepath.Join(root, name))
}

func (linuxHost) listHomes(root string) ([]string, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}
