package jobs

import (
	"context"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// The firewall (PLAN P3-D4): the panel's rows are the source of truth; the
// agent's nftables table is rebuilt from them on every change and every few
// minutes (which also drops expired blocks and repairs a reboot).
const (
	TypeFirewallSync  = "security:firewall"
	FirewallSyncEvery = 5 * time.Minute
)

func ports32(in []int32) []uint32 {
	out := make([]uint32, len(in))
	for i, p := range in {
		out[i] = uint32(p) // #nosec G115 -- CHECK keeps ports in 1..65535
	}
	return out
}

// ApplyFirewall sends the settings and the active blocks to the agent. Call
// it inside the transaction that changed them (with the settings row
// locked), so a refused change is not stored.
func ApplyFirewall(ctx context.Context, q *sqlc.Queries, ag *agentclient.Client, st sqlc.FirewallSetting) error {
	blocks, err := q.ActiveBlockCIDRs(ctx)
	if err != nil {
		return err
	}
	if _, err := ag.FirewallApply(ctx, st.Enabled, ports32(st.TcpPorts), ports32(st.UdpPorts), blocks); err != nil {
		return err
	}
	return q.MarkFirewallApplied(ctx, nil)
}

// firewallSync removes expired blocks and re-applies the table.
func (w *Worker) firewallSync(ctx context.Context, _ *asynq.Task) error {
	if w.Agent == nil || w.Pool == nil {
		return nil
	}
	return pgx.BeginFunc(ctx, w.Pool, func(tx pgx.Tx) error {
		q := w.Q.WithTx(tx)
		st, err := q.LockFirewallSettings(ctx)
		if err != nil {
			return err
		}
		expired, err := q.DeleteExpiredBlocks(ctx)
		if err != nil {
			return err
		}
		if !st.Enabled && expired == 0 {
			return nil
		}
		if err := ApplyFirewall(ctx, q, w.Agent, st); err != nil {
			code := agentclient.ErrorCode(err)
			if code == "firewall_unavailable" {
				return nil
			}
			w.Log.Warn("firewall.sync", "err", err)
			// Keep the deletion; record why the table could not be refreshed.
			msg := "the agent could not apply the firewall (" + code + ")"
			return q.MarkFirewallApplied(ctx, &msg)
		}
		return nil
	})
}
