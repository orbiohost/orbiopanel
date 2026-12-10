package server

import (
	"context"
	"log/slog"
	"regexp"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

var (
	requestIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	uuidRe      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// metaCarrier is implemented by every generated request type that has a `meta` field.
type metaCarrier interface {
	GetMeta() *agentv1.RequestMeta
}

// ValidateMeta enforces the RequestMeta contract shared by all commands.
func ValidateMeta(m *agentv1.RequestMeta) error {
	if m == nil {
		return status.Error(codes.InvalidArgument, "meta is required")
	}
	if !requestIDRe.MatchString(m.GetRequestId()) {
		return status.Error(codes.InvalidArgument, "meta.request_id is invalid")
	}
	if a := m.GetActorUserId(); a != "" && !uuidRe.MatchString(a) {
		return status.Error(codes.InvalidArgument, "meta.actor_user_id is invalid")
	}
	return nil
}

// UnaryInterceptor verifies the peer identity was established by the transport,
// validates RequestMeta, and writes one audit line per call.
func UnaryInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		p, ok := peer.FromContext(ctx)
		if !ok {
			return nil, status.Error(codes.PermissionDenied, "no peer")
		}
		pi, ok := p.AuthInfo.(PeerInfo)
		if !ok {
			// Defence in depth: never serve a connection that bypassed peercred.
			return nil, status.Error(codes.PermissionDenied, "unauthenticated transport")
		}
		mc, ok := req.(metaCarrier)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, "request has no meta")
		}
		meta := mc.GetMeta()
		if err := ValidateMeta(meta); err != nil {
			log.Warn("agent.call.rejected", "method", info.FullMethod, "peer_uid", pi.UID, "peer_pid", pi.PID, "reason", err.Error())
			return nil, err
		}
		resp, err := handler(ctx, req)
		log.Info("agent.call",
			"method", info.FullMethod,
			"request_id", meta.GetRequestId(),
			"actor_user_id", meta.GetActorUserId(),
			"peer_uid", pi.UID, "peer_pid", pi.PID,
			"code", status.Code(err).String(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
		return resp, err
	}
}

// streamMethods are the only streaming RPCs served, and whether the client
// streams too; any other stream is refused before its handler runs.
var streamMethods = map[string]struct{ clientStreams bool }{
	agentv1.AgentService_ReadFile_FullMethodName:     {clientStreams: false},
	agentv1.AgentService_OpenShell_FullMethodName:    {clientStreams: true},
	agentv1.AgentService_BuildRelease_FullMethodName: {clientStreams: false},
	agentv1.AgentService_AppLogs_FullMethodName:      {clientStreams: false},
}

// StreamInterceptor serves only allow-listed streams, enforces the peercred
// AuthInfo, validates the RequestMeta of the request message and writes one
// audit line per call.
func StreamInterceptor(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		p, ok := peer.FromContext(ss.Context())
		if !ok {
			return status.Error(codes.PermissionDenied, "no peer")
		}
		pi, ok := p.AuthInfo.(PeerInfo)
		if !ok {
			return status.Error(codes.PermissionDenied, "unauthenticated transport")
		}
		kind, allowed := streamMethods[info.FullMethod]
		if !allowed || info.IsClientStream != kind.clientStreams {
			log.Warn("agent.call.rejected", "method", info.FullMethod, "peer_uid", pi.UID, "peer_pid", pi.PID, "reason", "stream not allowed")
			return status.Error(codes.Unimplemented, "stream not allowed")
		}
		ms := &metaStream{ServerStream: ss, more: kind.clientStreams}
		err := handler(srv, ms)
		if ms.meta == nil {
			log.Warn("agent.call.rejected", "method", info.FullMethod, "peer_uid", pi.UID, "peer_pid", pi.PID, "reason", status.Convert(err).Message())
			return err
		}
		log.Info("agent.call",
			"method", info.FullMethod,
			"request_id", ms.meta.GetRequestId(),
			"actor_user_id", ms.meta.GetActorUserId(),
			"peer_uid", pi.UID, "peer_pid", pi.PID,
			"code", status.Code(err).String(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
		return err
	}
}

// metaStream validates the RequestMeta of the first request message before
// the handler sees it. Only a client-streaming method (more) may send more
// messages after it.
type metaStream struct {
	grpc.ServerStream
	meta *agentv1.RequestMeta
	more bool
}

func (m *metaStream) RecvMsg(msg any) error {
	if m.meta != nil {
		if !m.more {
			return status.Error(codes.InvalidArgument, "one request message only")
		}
		return m.ServerStream.RecvMsg(msg)
	}
	if err := m.ServerStream.RecvMsg(msg); err != nil {
		return err
	}
	mc, ok := msg.(metaCarrier)
	if !ok {
		return status.Error(codes.InvalidArgument, "request has no meta")
	}
	if err := ValidateMeta(mc.GetMeta()); err != nil {
		return err
	}
	m.meta = mc.GetMeta()
	return nil
}
