//go:build linux

package commands

import "golang.org/x/sys/unix"

func uname() (unameInfo, error) {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return unameInfo{}, err
	}
	return unameInfo{nodename: unix.ByteSliceToString(u.Nodename[:]), release: unix.ByteSliceToString(u.Release[:])}, nil
}
