//go:build !linux

package commands

import "io/fs"

func fsSpace(string) (total, used uint64, err error) { return 0, 0, errUnsupported }

func allocBytes(fi fs.FileInfo) (n, ino uint64, linked bool) {
	return uint64(max(fi.Size(), 0)), 0, false
}
