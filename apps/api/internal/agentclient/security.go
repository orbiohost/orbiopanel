package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// FirewallApply replaces the agent's nftables table (or removes it).
func (c *Client) FirewallApply(ctx context.Context, enabled bool, tcp, udp []uint32, blocked []string) (*agentv1.FirewallApplyResponse, error) {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	return c.api.FirewallApply(ctx, &agentv1.FirewallApplyRequest{Meta: Meta(ctx), Enabled: enabled, TcpPorts: tcp, UdpPorts: udp, Blocked: blocked})
}

// FirewallStatus reports whether the table exists, and lists it.
func (c *Client) FirewallStatus(ctx context.Context) (*agentv1.FirewallStatusResponse, error) {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	return c.api.FirewallStatus(ctx, &agentv1.FirewallStatusRequest{Meta: Meta(ctx)})
}

// SecurityChecks reads the host settings for the checklist.
func (c *Client) SecurityChecks(ctx context.Context) (*agentv1.SecurityChecksResponse, error) {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	return c.api.SecurityChecks(ctx, &agentv1.SecurityChecksRequest{Meta: Meta(ctx)})
}

// CrowdSecStatus lists CrowdSec's active decisions and counts its bouncers.
func (c *Client) CrowdSecStatus(ctx context.Context) (*agentv1.CrowdSecStatusResponse, error) {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	return c.api.CrowdSecStatus(ctx, &agentv1.CrowdSecStatusRequest{Meta: Meta(ctx)})
}

// CrowdSecDeleteDecision lifts one CrowdSec decision.
func (c *Client) CrowdSecDeleteDecision(ctx context.Context, id int64) error {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	_, err := c.api.CrowdSecDeleteDecision(ctx, &agentv1.CrowdSecDeleteDecisionRequest{Meta: Meta(ctx), Id: id})
	return err
}
