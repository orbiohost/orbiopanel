-- name: CreateSite :one
INSERT INTO sites (account_id, doc_root, php_version) VALUES ($1, $2, $3) RETURNING *;

-- name: GetSite :one
SELECT * FROM sites WHERE id = $1;

-- name: CountSitesForAccount :one
SELECT count(*)::int FROM sites WHERE account_id = $1;

-- name: ListSites :many
-- Sites with their account and primary domain. user_id NULL lists every
-- site (admins); otherwise the user's own sites and, for resellers, those of
-- their users. account_id NULL means every account.
SELECT sqlc.embed(s), a.name AS account_name, a.owner_id AS owner_id,
  COALESCE((SELECT d.name FROM domains d WHERE d.site_id = s.id AND d.is_primary), '')::text AS primary_domain,
  (SELECT count(*) FROM domains d WHERE d.site_id = s.id)::int AS domain_count
FROM sites s
JOIN hosting_accounts a ON a.id = s.account_id
JOIN users u ON u.id = a.owner_id
WHERE (sqlc.narg(user_id)::uuid IS NULL OR a.owner_id = sqlc.narg(user_id) OR u.parent_id = sqlc.narg(user_id))
  AND (sqlc.narg(account_id)::uuid IS NULL OR s.account_id = sqlc.narg(account_id))
ORDER BY primary_domain, s.created_at;

-- name: ListVhostRows :many
-- Every domain of every site the account's web server should serve. Sites
-- being deleted are left out. Ordered by name, not primary first: which
-- domain is primary is panel data, and changing it must not rewrite the
-- web server config (and restart the container).
SELECT s.id AS site_id, s.doc_root, s.php_version, d.name
FROM sites s JOIN domains d ON d.site_id = s.id
WHERE s.account_id = $1 AND s.status <> 'deleting'
ORDER BY s.id, d.name;

-- name: UpdateSite :one
UPDATE sites
SET php_version = sqlc.narg(php_version), doc_root = sqlc.arg(doc_root), status = 'provisioning', updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: MarkSiteDeleting :one
UPDATE sites SET status = 'deleting', updated_at = now() WHERE id = $1 RETURNING *;

-- name: MarkSiteProvisioning :exec
-- A domain change touches only the domains table; this shows the site as
-- pending until the apply job has written the new config.
UPDATE sites SET status = 'provisioning', updated_at = now() WHERE id = $1 AND status <> 'deleting';

-- name: ActivateSites :exec
-- After a successful apply, pending sites are live.
UPDATE sites SET status = 'active', updated_at = now()
WHERE account_id = $1 AND status IN ('provisioning', 'error');

-- name: DeleteRemovedSites :exec
-- After a successful apply, sites marked for deletion are gone from the server.
DELETE FROM sites WHERE account_id = $1 AND status = 'deleting';

-- name: FailSites :exec
UPDATE sites SET status = 'error', updated_at = now() WHERE account_id = $1 AND status = 'provisioning';

-- name: CreateDomain :one
INSERT INTO domains (site_id, name, is_primary, redirect_to_primary) VALUES (sqlc.arg(site_id)::uuid, $1, $2, $3) RETURNING *;

-- name: GetDomain :one
SELECT * FROM domains WHERE id = $1;

-- name: ListDomainsForSite :many
SELECT * FROM domains WHERE site_id = sqlc.arg(site_id)::uuid ORDER BY is_primary DESC, name;

-- name: CountDomainsForSite :one
SELECT count(*)::int FROM domains WHERE site_id = sqlc.arg(site_id)::uuid;

-- name: DeleteDomain :exec
DELETE FROM domains WHERE id = $1;

-- name: ClearPrimaryDomain :exec
UPDATE domains SET is_primary = false WHERE site_id = sqlc.arg(site_id)::uuid AND is_primary;

-- name: SetPrimaryDomain :exec
-- The primary is where redirects go, so it never redirects itself.
UPDATE domains SET is_primary = true, redirect_to_primary = false WHERE id = $1;

-- name: SetDomainDNSCheck :exec
UPDATE domains SET dns_check = $2, dns_checked_at = now() WHERE id = $1;

-- name: ListUncheckedDomains :many
-- Domains of the account's live sites that have never been checked.
SELECT d.* FROM domains d JOIN sites s ON s.id = d.site_id
WHERE s.account_id = $1 AND s.status <> 'deleting' AND d.dns_checked_at IS NULL
ORDER BY d.name
LIMIT 100;
