package server

import (
	"context"
	"errors"
	"fmt"
	"net"

	"google.golang.org/grpc/credentials"
)

// ErrPeerNotAllowed is returned when the connecting process is not the panel API.
var ErrPeerNotAllowed = errors.New("peer uid not allowed")

// PeerInfo is the kernel-verified identity of the connecting process.
type PeerInfo struct {
	credentials.CommonAuthInfo
	UID, GID uint32
	PID      int32
}

// AuthType implements credentials.AuthInfo.
func (PeerInfo) AuthType() string { return "peercred" }

// peerCredCreds is a server-only TransportCredentials that accepts a
// connection only if SO_PEERCRED reports an allowed uid. The check runs
// before any HTTP/2 bytes are read, so an unauthorised process cannot
// reach any RPC handler.
type peerCredCreds struct {
	allowed map[uint32]struct{}
}

// NewPeerCredCreds returns transport credentials that admit only the given uids.
func NewPeerCredCreds(uids ...uint32) credentials.TransportCredentials {
	m := make(map[uint32]struct{}, len(uids))
	for _, u := range uids {
		m[u] = struct{}{}
	}
	return &peerCredCreds{allowed: m}
}

func (p *peerCredCreds) ServerHandshake(c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a unix socket", ErrPeerNotAllowed)
	}
	info, err := peerCred(uc)
	if err != nil {
		return nil, nil, fmt.Errorf("read peer credentials: %w", err)
	}
	if _, ok := p.allowed[info.UID]; !ok {
		return nil, nil, fmt.Errorf("%w: uid %d", ErrPeerNotAllowed, info.UID)
	}
	info.CommonAuthInfo = credentials.CommonAuthInfo{SecurityLevel: credentials.PrivacyAndIntegrity}
	return c, info, nil
}

func (p *peerCredCreds) ClientHandshake(context.Context, string, net.Conn) (net.Conn, credentials.AuthInfo, error) {
	return nil, nil, errors.New("peercred credentials are server-side only")
}

func (p *peerCredCreds) Info() credentials.ProtocolInfo {
	return credentials.ProtocolInfo{SecurityProtocol: "peercred"}
}

func (p *peerCredCreds) Clone() credentials.TransportCredentials {
	m := make(map[uint32]struct{}, len(p.allowed))
	for k := range p.allowed {
		m[k] = struct{}{}
	}
	return &peerCredCreds{allowed: m}
}

// OverrideServerName is required by the interface; unused on the server.
func (p *peerCredCreds) OverrideServerName(string) error { return nil } //nolint:staticcheck
