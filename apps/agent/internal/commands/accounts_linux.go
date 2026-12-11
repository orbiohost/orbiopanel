//go:build linux

package commands

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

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
		if err := os.MkdirAll(root, 0o711); err != nil { //nolint:gosec // G301: traverse-only, so account users can reach their own home
			return -1, err
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if st.Uid != 0 || st.Mode&0o022 != 0 {
		_ = unix.Close(fd)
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

// ensureDirAt makes parent/name a directory owned by root:gid with mode
// 0750 and returns an fd for it. O_NOFOLLOW refuses a symlink in its place.
func ensureDirAt(parent int, name string, gid uint32) (int, error) {
	if err := unix.Mkdirat(parent, name, 0o750); err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err := unix.Fchown(fd, 0, int(gid)); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if err := unix.Fchmod(fd, 0o750); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// sameContent reports whether dir/name is a regular file holding want.
func sameContent(dir int, name string, want []byte) bool {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(want)) {
		return false
	}
	got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
	return err == nil && bytes.Equal(got, want)
}

// writeFileAt replaces dir/name with data (root:gid, 0640) through a
// temporary file and rename, so a reader never sees a half-written file.
func writeFileAt(dir int, name string, gid uint32, data []byte) error {
	tmp := ".tmp-" + name
	_ = unix.Unlinkat(dir, tmp, 0)
	fd, err := unix.Openat(dir, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Chown(0, int(gid))
	}
	if werr == nil {
		werr = f.Chmod(0o640)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = unix.Unlinkat(dir, tmp, 0)
		return werr
	}
	return unix.Renameat(dir, tmp, dir, name)
}

// runtimeDirs are the only directories writeRuntime creates, parents first.
var runtimeDirs = []string{"ols", "ols/vhosts"}

func (linuxHost) writeRuntime(root, name string, gid uint32, files map[string][]byte) error {
	_, err := writeTree(root, name, gid, runtimeDirs, files, "ols/vhosts")
	return err
}

// edgeDirs are the only directories writeEdge creates.
var edgeDirs = []string{"certs"}

func (linuxHost) writeEdge(dir string, gid uint32, files map[string][]byte, prune bool) (bool, error) {
	pruneDir := ""
	if prune {
		pruneDir = "certs"
	}
	return writeTree(filepath.Dir(dir), filepath.Base(dir), gid, edgeDirs, files, pruneDir)
}

// writeTree makes root/name (root:gid, 0750) and its subdirectories dirs
// (parents first) hold files (paths relative to root/name; root:gid, 0640),
// replacing changed files atomically and never following a symlink. If
// pruneDir is set, files in it that are not in files are deleted. root must
// be root-owned and not writable by group or others. Reports whether
// anything was written or deleted.
func writeTree(root, name string, gid uint32, dirs []string, files map[string][]byte, pruneDir string) (bool, error) {
	rfd, err := openRoot(root, true)
	if err != nil {
		return false, err
	}
	defer unix.Close(rfd)
	top, err := ensureDirAt(rfd, name, gid)
	if err != nil {
		return false, err
	}
	fds := map[string]int{"": top}
	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()
	for _, d := range dirs {
		parent, base := filepath.Split(d)
		fd, err := ensureDirAt(fds[strings.TrimSuffix(parent, "/")], base, gid)
		if err != nil {
			return false, err
		}
		fds[d] = fd
	}
	changed := false
	for rel, data := range files {
		parent, base := filepath.Split(rel)
		dir, ok := fds[strings.TrimSuffix(parent, "/")]
		if !ok || base == "" || strings.HasPrefix(base, ".") {
			return changed, errors.New("file outside the known directories")
		}
		if sameContent(dir, base, data) {
			continue
		}
		if err := writeFileAt(dir, base, gid, data); err != nil {
			return changed, err
		}
		changed = true
	}
	if pruneDir == "" {
		return changed, nil
	}
	pfd, ok := fds[pruneDir]
	if !ok {
		return changed, errors.New("prune directory not managed")
	}
	dup, err := unix.Dup(pfd) // os.File closes its fd; fds keeps the original
	if err != nil {
		return changed, err
	}
	pf := os.NewFile(uintptr(dup), pruneDir)
	names, err := pf.Readdirnames(-1)
	_ = pf.Close()
	if err != nil {
		return changed, err
	}
	for _, n := range names {
		if _, keep := files[pruneDir+"/"+n]; !keep {
			if err := unix.Unlinkat(pfd, n, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				return changed, err
			}
			changed = true
		}
	}
	return changed, nil
}

func (h linuxHost) removeRuntime(root, name string) (bool, error) { return h.removeHome(root, name) }

// cronDirs are the only directories writeCron and ensureCron create.
var cronDirs = []string{"cron", "cron/jobs"}

func (linuxHost) writeCron(root, name string, gid uint32, scripts map[string][]byte, crontab []byte) (bool, error) {
	// Scripts first, so the crontab never names a job that has no script.
	c1, err := writeTree(root, name, gid, cronDirs, scripts, "")
	if err != nil {
		return c1, err
	}
	all := make(map[string][]byte, len(scripts)+1)
	for k, v := range scripts {
		all[k] = v
	}
	all["cron/crontab"] = crontab
	c2, err := writeTree(root, name, gid, cronDirs, all, "cron/jobs")
	return c1 || c2, err
}

func (linuxHost) ensureCron(root, name string, gid uint32, crontab []byte) error {
	if _, err := writeTree(root, name, gid, cronDirs, nil, ""); err != nil {
		return err
	}
	rfd, err := openRoot(root, false)
	if err != nil {
		return err
	}
	defer unix.Close(rfd)
	fd, err := unix.Openat(rfd, name+"/cron", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	err = unix.Fstatat(fd, "crontab", &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return writeFileAt(fd, "crontab", gid, crontab)
	}
	return err
}
