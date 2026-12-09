// Package agentclient talks to the root agent over its Unix socket.
package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Client wraps the generated gRPC client.
type Client struct {
	cc  *grpc.ClientConn
	api agentv1.AgentServiceClient
}

// Dial prepares a lazy connection to the socket. The transport is a local
// Unix socket whose peer is verified by the agent (SO_PEERCRED), so no TLS.
func Dial(socket string) (*Client, error) {
	cc, err := grpc.NewClient("unix://"+socket,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(4<<20)),
	)
	if err != nil {
		return nil, err
	}
	return &Client{cc: cc, api: agentv1.NewAgentServiceClient(cc)}, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.cc.Close() }

// Meta builds RequestMeta from the request context.
func Meta(ctx context.Context) *agentv1.RequestMeta {
	info := reqctx.From(ctx)
	m := &agentv1.RequestMeta{RequestId: info.RequestID}
	if m.RequestId == "" {
		m.RequestId = "system"
	}
	if id := info.UserIDPtr(); id != nil {
		m.ActorUserId = id.String()
	}
	return m
}

// SystemInfo calls the agent's SystemInfo command with a 5 s timeout.
func (c *Client) SystemInfo(ctx context.Context) (*agentv1.SystemInfoResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.api.SystemInfo(ctx, &agentv1.SystemInfoRequest{Meta: Meta(ctx)})
}
