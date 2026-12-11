package commands

import (
	"io/fs"
	"syscall"
)

// linkCount is a file's number of hard links; 0 when unknown.
func linkCount(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink) //nolint:unconvert // uint32 on some architectures
	}
	return 0
}
