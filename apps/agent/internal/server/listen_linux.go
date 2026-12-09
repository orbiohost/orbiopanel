//go:build linux

package server

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ListenUnix creates the agent socket safely:
//   - the parent directory must be a real directory (not a symlink), mode 0750, group gid
//   - a stale socket is removed only if it really is a socket
//   - the socket is created under a restrictive umask, then set to 0660 root:gid
func ListenUnix(path string, gid int) (*net.UnixListener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if st.Mode()&fs.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("socket dir %s is not a directory", dir)
	}
	if err := os.Chown(dir, -1, gid); err != nil {
		return nil, fmt.Errorf("chown socket dir: %w", err)
	}
	// Group orbio-agent (the API) must traverse the directory; nobody else.
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // G302: 0750 is the intended mode
		return nil, err
	}

	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	old := unix.Umask(0o177)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	unix.Umask(old)
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(true)
	if err := os.Chown(path, -1, gid); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("chown socket: %w", err)
	}
	// The API (group orbio-agent) must connect, so the socket needs group rw.
	if err := os.Chmod(path, 0o660); err != nil { //nolint:gosec // G302: 0660 is the intended mode
		_ = l.Close()
		return nil, err
	}
	return l, nil
}
