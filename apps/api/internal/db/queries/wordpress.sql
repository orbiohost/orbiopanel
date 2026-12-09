-- name: GetWordpressInstallForSite :one
SELECT * FROM wordpress_installs WHERE site_id = $1;

-- name: StartWordpressInstall :one
-- A failed install may be tried again: its row is replaced. So may one
-- stuck "installing" for over two hours (the job's limit is one).
INSERT INTO wordpress_installs (site_id, status, path, admin_user, admin_email)
VALUES ($1, 'installing', $2, $3, $4)
ON CONFLICT (site_id) DO UPDATE
SET status = 'installing', path = EXCLUDED.path, admin_user = EXCLUDED.admin_user,
    admin_email = EXCLUDED.admin_email, version = '', lscache_enabled = false,
    database_id = NULL, db_user_id = NULL, last_scan = NULL, scanned_at = NULL,
    last_error = NULL, created_at = now(), updated_at = now()
WHERE wordpress_installs.status = 'failed'
   OR (wordpress_installs.status = 'installing' AND wordpress_installs.updated_at < now() - interval '2 hours')
RETURNING *;

-- name: SetWordpressDatabase :exec
UPDATE wordpress_installs SET database_id = $2, db_user_id = $3, updated_at = now() WHERE id = $1;

-- name: FinishWordpressInstall :exec
UPDATE wordpress_installs
SET status = 'active', version = $2, lscache_enabled = $3, last_scan = $4, scanned_at = now(),
    last_error = NULL, updated_at = now()
WHERE id = $1;

-- name: FailWordpressInstall :exec
UPDATE wordpress_installs SET status = 'failed', last_error = $2, updated_at = now() WHERE id = $1;

-- name: SetWordpressScan :exec
UPDATE wordpress_installs
SET version = $2, lscache_enabled = $3, last_scan = $4, scanned_at = now(), last_error = NULL, updated_at = now()
WHERE id = $1;

-- name: SetWordpressLsCache :exec
UPDATE wordpress_installs SET lscache_enabled = $2, updated_at = now() WHERE id = $1;

-- name: SetWordpressError :exec
UPDATE wordpress_installs SET last_error = $2, updated_at = now() WHERE id = $1;
