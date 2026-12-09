//go:build linux

package pathsafe

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// OpenBeneath opens rel (validated by Clean) relative to the directory root,
// letting the kernel guarantee the result stays inside root.
// flags are unix.O_* flags; O_CLOEXEC is always added.
func OpenBeneath(root, rel string, flags int, mode uint32) (*os.File, error) {
	c, err := Clean(rel)
	if err != nil {
		return nil, err
	}
	dirfd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirfd)
	how := &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC), //nolint:gosec // flags are non-negative O_* constants
		Mode:    uint64(mode),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS,
	}
	fd, err := unix.Openat2(dirfd, c, how)
	if err != nil {
		if errors.Is(err, unix.EXDEV) {
			return nil, ErrUnsafePath
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), c), nil
}
