-- name: GetFirewallSettings :one
SELECT * FROM firewall_settings;

-- name: LockFirewallSettings :one
SELECT * FROM firewall_settings FOR UPDATE;

-- name: UpdateFirewallSettings :one
UPDATE firewall_settings
SET enabled = @enabled, tcp_ports = @tcp_ports, udp_ports = @udp_ports, updated_at = now()
RETURNING *;

-- name: MarkFirewallApplied :exec
UPDATE firewall_settings SET applied_at = now(), apply_error = sqlc.narg(apply_error);

-- name: ListFirewallBlocks :many
SELECT b.id, b.cidr::text AS cidr, b.reason, b.expires_at, b.created_at, u.email AS created_by_email
FROM firewall_blocks b LEFT JOIN users u ON u.id = b.created_by
WHERE b.expires_at IS NULL OR b.expires_at > now()
ORDER BY b.created_at DESC
LIMIT 10000;

-- name: ActiveBlockCIDRs :many
SELECT cidr::text FROM firewall_blocks WHERE expires_at IS NULL OR expires_at > now() LIMIT 10000;

-- name: CountFirewallBlocks :one
SELECT count(*) FROM firewall_blocks WHERE expires_at IS NULL OR expires_at > now();

-- name: CreateFirewallBlock :one
INSERT INTO firewall_blocks (cidr, reason, created_by, expires_at)
VALUES (CAST(@cidr::text AS cidr), @reason, @created_by, sqlc.narg(expires_at))
ON CONFLICT (cidr) DO UPDATE SET reason = EXCLUDED.reason, expires_at = EXCLUDED.expires_at, created_by = EXCLUDED.created_by
RETURNING id, cidr::text AS cidr, reason, expires_at, created_at;

-- name: DeleteFirewallBlock :one
DELETE FROM firewall_blocks WHERE id = @id RETURNING cidr::text AS cidr;

-- name: DeleteExpiredBlocks :execrows
DELETE FROM firewall_blocks WHERE expires_at <= now();

-- name: RecentSignIns :many
SELECT e.id, e.created_at, e.ip, e.user_agent, e.method, e.result,
       COALESCE(u.email, e.email_attempted)::text AS email
FROM login_events e LEFT JOIN users u ON u.id = e.user_id
WHERE NOT @failed_only::bool OR e.result IN ('bad_credentials', 'bad_mfa', 'locked', 'disabled', 'rate_limited')
ORDER BY e.id DESC
LIMIT 100;

-- name: SignInCounts :one
SELECT count(*) FILTER (WHERE result = 'success') AS succeeded,
       count(*) FILTER (WHERE result IN ('bad_credentials', 'bad_mfa', 'locked', 'disabled', 'rate_limited')) AS failed
FROM login_events WHERE created_at > now() - interval '24 hours';

-- name: TopFailedSignInIPs :many
SELECT ip::inet AS ip, count(*) AS attempts, max(created_at)::timestamptz AS last_at
FROM login_events
WHERE ip IS NOT NULL AND created_at > now() - interval '24 hours'
  AND result IN ('bad_credentials', 'bad_mfa', 'locked', 'rate_limited')
GROUP BY ip ORDER BY attempts DESC, last_at DESC
LIMIT 10;

-- name: AdminsWithoutMFA :many
SELECT u.email::text AS email, count(*) OVER () AS total FROM users u
WHERE u.role = 'admin' AND u.status = 'active'
  AND NOT EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
  AND NOT EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id)
ORDER BY u.email LIMIT 20;

-- name: CertificateProblems :one
SELECT count(*) FILTER (WHERE status IN ('expiring', 'expired')) AS expiring,
       count(*) FILTER (WHERE status = 'failed') AS failed
FROM certificates;

-- BackupProblems counts active accounts whose backups are off, failing, or
-- have not succeeded in two days.
-- name: BackupProblems :one
SELECT count(*) FILTER (WHERE b.account_id IS NULL OR NOT b.enabled) AS off,
       count(*) FILTER (WHERE b.last_status = 'failed') AS failing,
       count(*) FILTER (WHERE b.enabled AND (b.last_finished_at IS NULL OR b.last_finished_at < now() - interval '48 hours')) AS stale,
       count(*) AS accounts
FROM hosting_accounts a LEFT JOIN account_backups b ON b.account_id = a.id
WHERE a.status = 'active' AND a.desired_status = 'active';
