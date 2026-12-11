-- name: GetAccountBackups :one
SELECT * FROM account_backups WHERE account_id = @account_id;

-- name: CreateAccountBackups :one
INSERT INTO account_backups (account_id, password_sealed, run_minute)
VALUES (@account_id, @password_sealed, @run_minute)
ON CONFLICT (account_id) DO UPDATE SET account_id = EXCLUDED.account_id
RETURNING *;

-- name: UpdateAccountBackups :one
UPDATE account_backups
SET enabled = @enabled, keep_daily = @keep_daily, keep_weekly = @keep_weekly,
    keep_monthly = @keep_monthly, run_minute = @run_minute, updated_at = now()
WHERE account_id = @account_id
RETURNING *;

-- MarkBackupStarted claims the next run; false when one started in the last
-- minute and has not finished (another worker took it).
-- name: MarkBackupStarted :one
UPDATE account_backups SET last_started_at = now()
WHERE account_id = @account_id
  AND (last_started_at IS NULL OR last_finished_at >= last_started_at OR last_started_at < now() - interval '1 minute')
RETURNING account_id;

-- name: FinishBackup :exec
UPDATE account_backups
SET last_finished_at = now(), last_status = @status, last_error = @error
WHERE account_id = @account_id;

-- ActiveAccountsWithoutBackups are accounts that need a backup row.
-- name: ActiveAccountsWithoutBackups :many
SELECT a.id FROM hosting_accounts a
LEFT JOIN account_backups b ON b.account_id = a.id
WHERE b.account_id IS NULL AND a.status = 'active' AND a.desired_status = 'active'
LIMIT 500;

-- DueBackups are the accounts whose daily backup is due: on, active, the
-- run minute passed today (UTC) and nothing started in the last 20 hours.
-- name: DueBackups :many
SELECT b.account_id, a.owner_id FROM account_backups b
JOIN hosting_accounts a ON a.id = b.account_id
WHERE b.enabled AND a.status = 'active' AND a.desired_status = 'active'
  AND (b.last_started_at IS NULL OR b.last_started_at < now() - interval '20 hours')
  AND (extract(hour FROM now() AT TIME ZONE 'UTC') * 60 + extract(minute FROM now() AT TIME ZONE 'UTC'))::int >= b.run_minute
ORDER BY b.run_minute
LIMIT 200;

-- name: ListBackupSnapshots :many
SELECT * FROM backup_snapshots WHERE account_id = @account_id AND destination = @destination
ORDER BY created_at DESC LIMIT 500;

-- name: CountOtherDestinationSnapshots :one
SELECT count(*) FROM backup_snapshots WHERE account_id = @account_id AND destination <> @destination;

-- name: GetBackupSnapshot :one
SELECT * FROM backup_snapshots WHERE id = @id;

-- name: CreateBackupSnapshot :one
INSERT INTO backup_snapshots (account_id, snapshot_id, files, total_bytes, added_bytes, databases, trigger, destination)
VALUES (@account_id, @snapshot_id, @files, @total_bytes, @added_bytes, @databases, @trigger, @destination)
ON CONFLICT (account_id, snapshot_id) DO UPDATE SET files = EXCLUDED.files
RETURNING *;

-- DeleteForgottenSnapshots removes the rows of snapshots retention dropped.
-- name: DeleteForgottenSnapshots :execrows
DELETE FROM backup_snapshots
WHERE account_id = @account_id AND destination = @destination AND NOT (snapshot_id = ANY(@kept::text[]));

-- name: GetBackupDestination :one
SELECT * FROM backup_destination WHERE id;

-- name: UpdateBackupDestination :one
UPDATE backup_destination
SET kind = @kind, s3_endpoint = @s3_endpoint, s3_bucket = @s3_bucket, s3_prefix = @s3_prefix,
    s3_region = @s3_region, s3_access_key_id = @s3_access_key_id, s3_secret_sealed = @s3_secret_sealed,
    s3_insecure_http = @s3_insecure_http, updated_at = now()
WHERE id
RETURNING *;
