package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

const (
	statsCallTimeout = 30 * time.Second
	// The disk walk stops itself after three minutes.
	diskCallTimeout = 4 * time.Minute
)

// HostMetrics returns the host's counters.
func (c *Client) HostMetrics(ctx context.Context) (*agentv1.HostMetricsResponse, error) {
	ctx, cancel := c.call(ctx, statsCallTimeout)
	defer cancel()
	return c.api.HostMetrics(ctx, &agentv1.HostMetricsRequest{Meta: Meta(ctx)})
}

// AccountMetrics returns the counters of every running account container
// and app container.
func (c *Client) AccountMetrics(ctx context.Context) ([]*agentv1.AccountUsage, []*agentv1.AppUsage, error) {
	ctx, cancel := c.call(ctx, statsCallTimeout)
	defer cancel()
	res, err := c.api.AccountMetrics(ctx, &agentv1.AccountMetricsRequest{Meta: Meta(ctx)})
	return res.GetAccounts(), res.GetApps(), err
}

// DiskUsage measures one account's home.
func (c *Client) DiskUsage(ctx context.Context, a Account) (*agentv1.DiskUsageResponse, error) {
	ctx, cancel := c.call(ctx, diskCallTimeout)
	defer cancel()
	return c.api.DiskUsage(ctx, &agentv1.DiskUsageRequest{Meta: Meta(ctx), Account: a.ref()})
}

// EdgeTraffic returns per-host request and byte counters from Caddy.
func (c *Client) EdgeTraffic(ctx context.Context) (*agentv1.EdgeTrafficResponse, error) {
	ctx, cancel := c.call(ctx, statsCallTimeout)
	defer cancel()
	return c.api.EdgeTraffic(ctx, &agentv1.EdgeTrafficRequest{Meta: Meta(ctx)})
}
