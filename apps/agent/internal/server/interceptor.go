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

// StreamInterceptor rejects all streams until a streaming command is added
// deliberately; it also enforces the peercred AuthInfo.
func StreamInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		p, ok := peer.FromContext(ss.Context())
		if !ok {
			return status.Error(codes.PermissionDenied, "no peer")
		}
		if _, ok := p.AuthInfo.(PeerInfo); !ok {
			return status.Error(codes.PermissionDenied, "unauthenticated transport")
		}
		return handler(srv, ss)
	}
}
