package commands

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

// fsSpace returns the size and used bytes of the filesystem holding path.
func fsSpace(path string) (total, used uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bs := uint64(st.Bsize) //nolint:gosec // block size is positive
	return st.Blocks * bs, (st.Blocks - st.Bfree) * bs, nil
}

// allocBytes is the space a file takes on disk (st_blocks), with its inode
// when it has more than one link so the caller can count it once.
func allocBytes(fi fs.FileInfo) (n, ino uint64, linked bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return uint64(max(fi.Size(), 0)), 0, false
	}
	return uint64(max(st.Blocks, 0)) * 512, st.Ino, st.Nlink > 1 && !fi.IsDir()
}
