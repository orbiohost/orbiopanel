-- name: CreateHostingAccount :one
INSERT INTO hosting_accounts (owner_id, name, package_id, limits)
VALUES (@owner_id, @name, sqlc.narg(package_id), coalesce(sqlc.narg(limits)::jsonb, '{}')) RETURNING *;

-- name: GetHostingAccount :one
SELECT * FROM hosting_accounts WHERE id = $1;

-- name: ListHostingAccounts :many
-- Every account with its owner, for admins.
SELECT sqlc.embed(a), u.email AS owner_email, u.name AS owner_name,
  coalesce((SELECT p.name FROM packages p WHERE p.id = a.package_id), '')::text AS package_name
FROM hosting_accounts a JOIN users u ON u.id = a.owner_id
ORDER BY a.name;

-- name: ListHostingAccountsForUser :many
-- Accounts a user owns, plus (for resellers) accounts owned by their users.
SELECT sqlc.embed(a), u.email AS owner_email, u.name AS owner_name,
  coalesce((SELECT p.name FROM packages p WHERE p.id = a.package_id), '')::text AS package_name
FROM hosting_accounts a JOIN users u ON u.id = a.owner_id
WHERE a.owner_id = sqlc.arg(user_id) OR u.parent_id = sqlc.arg(user_id)
ORDER BY a.name;

-- name: ListAllHostingAccounts :many
SELECT * FROM hosting_accounts ORDER BY name;

-- name: SetHostingAccountState :one
UPDATE hosting_accounts
SET status = $2, desired_status = $3, last_error = $4, updated_at = now()
WHERE id = $1
RETURNING *;

-- name: TransitionHostingAccount :one
-- Starts a change only if the account is in one of the given statuses, so two
-- requests cannot start conflicting jobs. No row returned = not allowed now.
-- skip_held refuses accounts an administrator has suspended; held, when
-- given, sets that mark.
UPDATE hosting_accounts
SET status = sqlc.arg(status), desired_status = sqlc.arg(desired_status), last_error = NULL,
    held = coalesce(sqlc.narg(held), held), updated_at = now()
WHERE id = sqlc.arg(id) AND status = ANY(sqlc.arg(from_statuses)::text[])
  AND NOT (held AND sqlc.arg(skip_held)::boolean)
RETURNING *;

-- name: StartSiteChange :one
-- Marks the account busy for a change to its sites. Keeps desired_status
-- and refuses accounts that are being (or failed being) deleted. No row
-- returned = another change is running or the account is going away.
UPDATE hosting_accounts
SET status = 'provisioning', last_error = NULL, updated_at = now()
WHERE id = $1 AND status IN ('active', 'suspended', 'error') AND desired_status <> 'deleted'
RETURNING *;

-- name: DeleteHostingAccount :exec
DELETE FROM hosting_accounts WHERE id = $1;

-- name: SetHostingAccountRuntimeState :exec
UPDATE hosting_accounts SET runtime_state = $2 WHERE id = $1;
