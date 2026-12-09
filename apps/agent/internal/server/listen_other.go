//go:build !linux

package server

import (
	"errors"
	"net"
)

// ListenUnix is only supported on linux (the agent's only target).
func ListenUnix(string, int) (*net.UnixListener, error) {
	return nil, errors.New("orbiopanel-agent runs on linux only")
}
