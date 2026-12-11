// Package agentclient talks to the root agent over its Unix socket.
package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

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

// Account is how the API names a hosting account to the agent.
type Account struct {
	Name string
	UID  uint32
}

func (a Account) ref() *agentv1.AccountRef { return &agentv1.AccountRef{Name: a.Name, Uid: a.UID} }

// EnsureAccount creates or repairs the account's Linux user and home.
func (c *Client) EnsureAccount(ctx context.Context, a Account) (*agentv1.EnsureAccountResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return c.api.EnsureAccount(ctx, &agentv1.EnsureAccountRequest{Meta: Meta(ctx), Account: a.ref()})
}

// DeleteAccount removes the account's Linux user and home. Deleting a large
// home directory can take a while, hence the long timeout.
func (c *Client) DeleteAccount(ctx context.Context, a Account) (*agentv1.DeleteAccountResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return c.api.DeleteAccount(ctx, &agentv1.DeleteAccountRequest{Meta: Meta(ctx), Account: a.ref()})
}

// SetDiskLimit sets the account's disk limit in MiB, 0 for none. It reports
// whether the server enforces it.
func (c *Client) SetDiskLimit(ctx context.Context, a Account, mb uint64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := c.api.SetDiskLimit(ctx, &agentv1.SetDiskLimitRequest{Meta: Meta(ctx), Account: a.ref(), LimitMb: mb})
	if status.Code(err) == codes.Unimplemented {
		return false, nil // an agent from before disk limits
	}
	return r.GetEnforced(), err
}

// SetAccountSuspended locks or unlocks the account.
func (c *Client) SetAccountSuspended(ctx context.Context, a Account, suspended bool) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err := c.api.SetAccountSuspended(ctx, &agentv1.SetAccountSuspendedRequest{Meta: Meta(ctx), Account: a.ref(), Suspended: suspended})
	return err
}

// ListAccounts returns the accounts the agent finds on the server.
func (c *Client) ListAccounts(ctx context.Context) ([]*agentv1.AccountState, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := c.api.ListAccounts(ctx, &agentv1.ListAccountsRequest{Meta: Meta(ctx)})
	return r.GetAccounts(), err
}

// Runtime describes what an account's container should look like.
type Runtime struct {
	Port      uint32
	MemoryMB  uint32 // 0 = agent default
	CPUMillis uint32
	Pids      uint32
	Vhosts    []*agentv1.Vhost
	Suspended bool
}

// EnsureAccountRuntime writes the account's web server config and makes its
// container match. Recreating a container includes stopping the old one
// (up to 20 s), hence the timeout.
func (c *Client) EnsureAccountRuntime(ctx context.Context, a Account, r Runtime) (*agentv1.EnsureAccountRuntimeResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return c.api.EnsureAccountRuntime(ctx, &agentv1.EnsureAccountRuntimeRequest{
		Meta: Meta(ctx), Account: a.ref(), HostPort: r.Port, Vhosts: r.Vhosts, Suspended: r.Suspended,
		Limits: &agentv1.RuntimeLimits{MemoryMb: r.MemoryMB, CpuMillis: r.CPUMillis, Pids: r.Pids},
	})
}

// RemoveAccountRuntime removes the account's container, network and config.
func (c *Client) RemoveAccountRuntime(ctx context.Context, a Account) (*agentv1.RemoveAccountRuntimeResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return c.api.RemoveAccountRuntime(ctx, &agentv1.RemoveAccountRuntimeRequest{Meta: Meta(ctx), Account: a.ref()})
}

// ApplyEdge replaces every site route on the edge (Caddy) with hosts.
func (c *Client) ApplyEdge(ctx context.Context, hosts []*agentv1.EdgeHost) (*agentv1.ApplyEdgeResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return c.api.ApplyEdge(ctx, &agentv1.ApplyEdgeRequest{Meta: Meta(ctx), Hosts: hosts})
}

// knownCodes are the agent's stable error messages that are safe to show.
var knownCodes = map[string]bool{
	"disk_limit_failed": true, "invalid_disk_limit": true,
	"invalid_account": true, "agent_not_root": true, "account_conflict": true,
	"account_missing": true, "account_busy": true, "accounts_root_unsafe": true,
	"runtime_unavailable": true, "runtime_image_missing": true, "port_in_use": true, "network_pool_exhausted": true,
	"invalid_runtime_request": true, "doc_root_blocked": true, "stats_unavailable": true,
	"edge_disabled": true, "edge_unavailable": true, "invalid_edge_request": true,
	// File manager.
	"invalid_path": true, "path_not_found": true, "path_exists": true, "not_a_directory": true,
	"not_a_file": true, "path_is_symlink": true, "permission_denied": true, "reserved_path": true,
	"managed_folder_blocked": true, "file_too_large": true, "file_changed": true, "disk_full": true,
	"invalid_upload": true, "upload_not_found": true, "upload_offset_mismatch": true,
	"upload_too_large": true, "upload_incomplete": true, "trash_not_found": true,
	"too_many_entries": true, "invalid_mode": true, "archive_invalid": true,
	"archive_too_large": true, "archive_unsafe": true, "archive_mixed_folders": true,
	// Databases.
	"databases_unavailable": true, "invalid_db_name": true, "invalid_db_access": true,
	"db_exists": true, "db_not_found": true, "db_user_exists": true, "db_user_not_found": true,
	"invalid_dump_path": true, "db_export_failed": true, "db_busy": true,
	// WordPress.
	"invalid_wp_request": true, "wp_busy": true, "wp_runtime_not_running": true,
	"wp_docroot_missing": true, "wp_docroot_not_empty": true, "wp_not_installed": true, "wp_bad_output": true,
	// Terminal.
	"invalid_shell_request": true, "shell_busy": true, "runtime_not_running": true,
	// Cron.
	"invalid_cron_request": true,
	// Apps.
	"apps_unavailable": true, "invalid_app_request": true, "build_busy": true, "clone_failed": true,
	"build_failed": true, "release_command_failed": true, "build_timeout": true, "release_missing": true, "app_not_running": true,
	// Backups.
	"backups_unavailable": true, "backup_busy": true, "backup_failed": true, "invalid_backup_request": true,
	"restore_target_exists": true, "snapshot_missing": true,
	"invalid_backup_destination": true, "backup_destination_failed": true,
	// Mail.
	"mail_unavailable": true, "mail_failed": true, "mail_in_use": true, "mail_not_in_snapshot": true, "invalid_mail_request": true,
	// Firewall.
	"firewall_unavailable": true, "invalid_firewall_request": true, "firewall_failed": true,
	// Malware.
	"malware_unavailable": true, "malware_busy": true, "malware_scan_failed": true, "invalid_malware_request": true,
	// CrowdSec.
	"crowdsec_unavailable": true, "crowdsec_failed": true, "decision_not_found": true, "invalid_crowdsec_request": true,
}

// ErrorCode returns the agent's stable error code for err, "agent_unavailable"
// if the agent could not be reached, or "agent_error" for anything else.
func ErrorCode(err error) string {
	st, ok := status.FromError(err)
	if !ok {
		return "agent_error"
	}
	// First: an agent that answers "the bucket is unavailable" is itself there.
	if knownCodes[st.Message()] {
		return st.Message()
	}
	if st.Code() == codes.Unavailable || st.Code() == codes.DeadlineExceeded {
		return "agent_unavailable"
	}
	return "agent_error"
}
