// Package server wires the agent gRPC server to a Unix socket.
package server

import (
	"log/slog"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
)

// Options configures New.
type Options struct {
	AllowedUIDs []uint32
	Logger      *slog.Logger
}

// New builds a gRPC server that serves only the AgentService, only to allowed peers.
func New(svc agentv1.AgentServiceServer, opt Options) *grpc.Server {
	s := grpc.NewServer(
		grpc.Creds(NewPeerCredCreds(opt.AllowedUIDs...)),
		grpc.UnaryInterceptor(UnaryInterceptor(opt.Logger)),
		grpc.StreamInterceptor(StreamInterceptor(opt.Logger)),
		// Upload chunks (4 MiB) and whole edited files (5 MiB) plus framing.
		grpc.MaxRecvMsgSize(6<<20),
		grpc.MaxSendMsgSize(4<<20),
		grpc.MaxConcurrentStreams(64),
		grpc.ConnectionTimeout(5*time.Second),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}),
	)
	agentv1.RegisterAgentServiceServer(s, svc)
	return s
}
