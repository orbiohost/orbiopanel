-- name: ListPackages :many
SELECT sqlc.embed(p), (SELECT count(*) FROM hosting_accounts a WHERE a.package_id = p.id) AS accounts
FROM packages p WHERE p.owner_id IS NOT DISTINCT FROM sqlc.narg(owner) ORDER BY lower(p.name);

-- name: GetPackageForShare :one
-- Holds off changes to the package while an account takes over its limits.
-- owner NULL: one of the server's packages.
SELECT * FROM packages WHERE id = @id AND owner_id IS NOT DISTINCT FROM sqlc.narg(owner) FOR SHARE;

-- name: GetPackageForUpdate :one
SELECT * FROM packages WHERE id = @id AND owner_id IS NOT DISTINCT FROM sqlc.narg(owner) FOR UPDATE;

-- name: CreatePackage :one
INSERT INTO packages (name, limits, owner_id) VALUES (@name, @limits, sqlc.narg(owner)) RETURNING *;

-- name: UpdatePackage :one
UPDATE packages SET name = @name, limits = @limits, updated_at = now() WHERE id = @id RETURNING *;

-- name: DeletePackage :exec
DELETE FROM packages WHERE id = $1;

-- name: CountPackageAccounts :one
SELECT count(*) FROM hosting_accounts WHERE package_id = $1;

-- name: CopyPackageLimits :execrows
-- Gives every account of a package the package's limits.
UPDATE hosting_accounts a SET limits = p.limits, updated_at = now()
FROM packages p WHERE p.id = a.package_id AND p.id = $1;

-- name: SetAccountPackage :one
UPDATE hosting_accounts SET package_id = sqlc.narg(package_id), limits = @limits, updated_at = now()
WHERE id = @id AND desired_status <> 'deleted' RETURNING *;

-- name: ListPackageAccountIDs :many
SELECT id FROM hosting_accounts WHERE package_id = $1 ORDER BY name;

-- name: GetAccountUsage :one
-- What the account holds of everything its limits count.
SELECT coalesce((SELECT p.name FROM packages p WHERE p.id = a.package_id), '')::text AS package_name,
  (SELECT count(*) FROM sites s WHERE s.account_id = a.id) AS sites,
  (SELECT count(*) FROM customer_databases d WHERE d.account_id = a.id) AS databases,
  (SELECT count(*) FROM mailboxes m JOIN mail_domains md ON md.id = m.domain_id WHERE md.account_id = a.id) AS mailboxes,
  (SELECT count(*) FROM apps x WHERE x.account_id = a.id) AS apps
FROM hosting_accounts a WHERE a.id = $1;

-- name: ListResellerAccountLimits :many
-- The accounts a reseller answers for: their own and their customers'.
SELECT a.id, a.package_id, a.limits
FROM hosting_accounts a JOIN users u ON u.id = a.owner_id
WHERE a.owner_id = @reseller::uuid OR u.parent_id = @reseller::uuid;

-- name: SetResellerLimits :one
UPDATE users SET reseller_limits = @reseller_limits, updated_at = now() WHERE id = @id AND role = 'reseller' RETURNING *;

-- name: DetachResellerPackages :exec
-- Takes a user's accounts out of the packages of every reseller but the one
-- given. They keep the limits they have.
UPDATE hosting_accounts a SET package_id = NULL, updated_at = now()
FROM packages p WHERE p.id = a.package_id AND a.owner_id = @owner::uuid
  AND p.owner_id IS NOT NULL AND p.owner_id IS DISTINCT FROM sqlc.narg(reseller)::uuid;

-- name: EndReselling :exec
-- For a user who is no longer a reseller, after DetachResellerPackages.
WITH gone AS (DELETE FROM packages WHERE owner_id = @id::uuid)
UPDATE users SET reseller_limits = NULL WHERE id = @id::uuid;
