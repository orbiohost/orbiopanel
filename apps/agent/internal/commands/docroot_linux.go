//go:build linux

package commands

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// starterIndex is put into a document root the agent had to create, so a new
// site answers with a page instead of a 404. It is never written into a
// folder that already existed, so it cannot overwrite anyone's work.
var starterIndex = []byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Site ready</title></head>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;line-height:1.5">
<h1>This site is ready</h1>
<p>Upload your files to replace this page.</p>
</body>
</html>
`)

// ensureDocRoots works from a descriptor of the home and walks each path one
// segment at a time with O_NOFOLLOW, so a symlink the account user planted
// anywhere along the way is refused rather than followed. The agent runs as
// root, but only ever creates directories inside the home and hands them to
// the account's uid.
func (linuxHost) ensureDocRoots(root, name string, uid, gid uint32, docRoots []string) error {
	rfd, err := openRoot(root, false)
	if err != nil {
		return err
	}
	defer unix.Close(rfd)
	home, err := unix.Openat(rfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(home)
	for _, rel := range docRoots {
		if !ValidDocRoot(rel) {
			return errDocRootBlocked
		}
		if err := ensureDocRoot(home, rel, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

func ensureDocRoot(home int, rel string, uid, gid uint32) error {
	cur, err := unix.Dup(home)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(cur) }()
	created := false
	for seg := range strings.SplitSeq(rel, "/") {
		err := unix.Mkdirat(cur, seg, 0o755)
		made := err == nil
		if err != nil && !errors.Is(err, unix.EEXIST) {
			return err
		}
		next, err := unix.Openat(cur, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return errDocRootBlocked
		}
		if err != nil {
			return err
		}
		_ = unix.Close(cur)
		cur = next
		if made {
			// Mkdirat applied the umask; set the mode and owner explicitly.
			if err := unix.Fchown(cur, int(uid), int(gid)); err != nil {
				return err
			}
			if err := unix.Fchmod(cur, 0o755); err != nil {
				return err
			}
		}
		created = made
	}
	if !created {
		return nil
	}
	fd, err := unix.Openat(cur, "index.html", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if errors.Is(err, unix.EEXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), "index.html")
	_, werr := f.Write(starterIndex)
	if werr == nil {
		werr = f.Chown(int(uid), int(gid))
	}
	if werr == nil {
		werr = f.Chmod(0o644)
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}
