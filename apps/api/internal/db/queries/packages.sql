-- name: ListPackages :many
SELECT sqlc.embed(p), (SELECT count(*) FROM hosting_accounts a WHERE a.package_id = p.id) AS accounts
FROM packages p ORDER BY lower(p.name);

-- name: GetPackageForShare :one
-- Holds off changes to the package while an account takes over its limits.
SELECT * FROM packages WHERE id = $1 FOR SHARE;

-- name: GetPackageForUpdate :one
SELECT * FROM packages WHERE id = $1 FOR UPDATE;

-- name: CreatePackage :one
INSERT INTO packages (name, limits) VALUES (@name, @limits) RETURNING *;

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
