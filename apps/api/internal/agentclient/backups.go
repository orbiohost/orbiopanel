package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// backupTimeout bounds a backup, restore or prune (the agent allows 6 h).
const backupTimeout = 6*time.Hour + 5*time.Minute

// BackupAccount snapshots the account's home with restic.
func (c *Client) BackupAccount(ctx context.Context, a Account, password string) (*agentv1.BackupAccountResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: Meta(ctx), Account: a.ref(), Password: password})
}

// CleanBackupStaging removes the dump folder a failed backup left behind.
func (c *Client) CleanBackupStaging(ctx context.Context, a Account) error {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	_, err := c.api.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: Meta(ctx), Account: a.ref(), CleanupOnly: true})
	return err
}

// ListBackupFiles lists one folder of a snapshot.
func (c *Client) ListBackupFiles(ctx context.Context, a Account, password, snapshot, path string) (*agentv1.ListBackupFilesResponse, error) {
	ctx, cancel := c.call(ctx, 10*time.Minute)
	defer cancel()
	return c.api.ListBackupFiles(ctx, &agentv1.ListBackupFilesRequest{Meta: Meta(ctx), Account: a.ref(), Password: password, SnapshotId: snapshot, Path: path})
}

// RestoreBackup restores a path of a snapshot.
func (c *Client) RestoreBackup(ctx context.Context, a Account, password, snapshot, path string, overwrite bool) (*agentv1.RestoreBackupResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: Meta(ctx), Account: a.ref(), Password: password, SnapshotId: snapshot, Path: path, Overwrite: overwrite})
}

// ForgetBackups applies the retention policy and prunes.
func (c *Client) ForgetBackups(ctx context.Context, a Account, password string, daily, weekly, monthly uint32) (*agentv1.ForgetBackupsResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.ForgetBackups(ctx, &agentv1.ForgetBackupsRequest{Meta: Meta(ctx), Account: a.ref(), Password: password, KeepDaily: daily, KeepWeekly: weekly, KeepMonthly: monthly})
}

// RemoveBackups deletes the account's repository.
func (c *Client) RemoveBackups(ctx context.Context, a Account) (bool, error) {
	ctx, cancel := c.call(ctx, 10*time.Minute)
	defer cancel()
	r, err := c.api.RemoveBackups(ctx, &agentv1.RemoveBackupsRequest{Meta: Meta(ctx), Account: a.ref()})
	return r.GetRemoved(), err
}
