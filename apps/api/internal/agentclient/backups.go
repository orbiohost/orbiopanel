package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// backupTimeout bounds a backup, restore or prune (the agent allows 6 h).
const backupTimeout = 6*time.Hour + 5*time.Minute

// BackupRepo is an account's restic repository: its password, and the S3
// bucket it lives in (nil: the server's local backup folder).
type BackupRepo struct {
	Password string
	S3       *agentv1.BackupS3
}

// BackupAccount snapshots the account's home with restic; manifest (JSON,
// may be nil) is written into the snapshot as .orbio-backup/manifest.json.
func (c *Client) BackupAccount(ctx context.Context, a Account, r BackupRepo, manifest []byte) (*agentv1.BackupAccountResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: Meta(ctx), Account: a.ref(), Password: r.Password, S3: r.S3, Manifest: manifest})
}

// CleanBackupStaging removes the staging folder (dumps, a database restore).
func (c *Client) CleanBackupStaging(ctx context.Context, a Account) error {
	ctx, cancel := c.call(ctx, time.Minute)
	defer cancel()
	_, err := c.api.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: Meta(ctx), Account: a.ref(), CleanupOnly: true})
	return err
}

// ListBackupFiles lists one folder of a snapshot.
func (c *Client) ListBackupFiles(ctx context.Context, a Account, r BackupRepo, snapshot, path string) (*agentv1.ListBackupFilesResponse, error) {
	ctx, cancel := c.call(ctx, 10*time.Minute)
	defer cancel()
	return c.api.ListBackupFiles(ctx, &agentv1.ListBackupFilesRequest{Meta: Meta(ctx), Account: a.ref(), Password: r.Password, S3: r.S3, SnapshotId: snapshot, Path: path})
}

// RestoreBackup restores a path of a snapshot: in place, into a new
// restored-<snapshot> folder, or (intoStaging) into .orbio-backup/restore.
func (c *Client) RestoreBackup(ctx context.Context, a Account, r BackupRepo, snapshot, path string, overwrite, intoStaging bool) (*agentv1.RestoreBackupResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: Meta(ctx), Account: a.ref(), Password: r.Password, S3: r.S3, SnapshotId: snapshot, Path: path, Overwrite: overwrite, IntoStaging: intoStaging})
}

// ForgetBackups applies the retention policy and prunes.
func (c *Client) ForgetBackups(ctx context.Context, a Account, r BackupRepo, daily, weekly, monthly uint32) (*agentv1.ForgetBackupsResponse, error) {
	ctx, cancel := c.call(ctx, backupTimeout)
	defer cancel()
	return c.api.ForgetBackups(ctx, &agentv1.ForgetBackupsRequest{Meta: Meta(ctx), Account: a.ref(), Password: r.Password, S3: r.S3, KeepDaily: daily, KeepWeekly: weekly, KeepMonthly: monthly})
}

// RemoveBackups deletes the account's local repository and, with an S3
// destination, every snapshot there.
func (c *Client) RemoveBackups(ctx context.Context, a Account, r BackupRepo) (bool, error) {
	timeout := 10 * time.Minute
	if r.S3 != nil {
		timeout = backupTimeout
	}
	ctx, cancel := c.call(ctx, timeout)
	defer cancel()
	res, err := c.api.RemoveBackups(ctx, &agentv1.RemoveBackupsRequest{Meta: Meta(ctx), Account: a.ref(), S3: r.S3, Password: r.Password})
	return res.GetRemoved(), err
}
