//go:build linux

package server

import (
	"net"

	"golang.org/x/sys/unix"
)

func peerCred(uc *net.UnixConn) (PeerInfo, error) {
	raw, err := uc.SyscallConn()
	if err != nil {
		return PeerInfo{}, err
	}
	var cred *unix.Ucred
	var serr error
	if err := raw.Control(func(fd uintptr) {
		cred, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return PeerInfo{}, err
	}
	if serr != nil {
		return PeerInfo{}, serr
	}
	return PeerInfo{UID: cred.Uid, GID: cred.Gid, PID: cred.Pid}, nil
}
