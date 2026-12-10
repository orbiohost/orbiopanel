//go:build !linux

package commands

import "io/fs"

// linkCount is unknown off Linux.
func linkCount(fs.FileInfo) uint64 { return 0 }
