//go:build !linux

package server

import (
	"errors"
	"net"
)

func peerCred(*net.UnixConn) (PeerInfo, error) {
	return PeerInfo{}, errors.New("SO_PEERCRED is only available on linux")
}
