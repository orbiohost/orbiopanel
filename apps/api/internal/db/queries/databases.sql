-- name: LockHostingAccount :one
-- Serialises database changes of one account (limits, grant updates).
SELECT id FROM hosting_accounts WHERE id = $1 FOR UPDATE;

-- name: CreateCustomerDatabase :one
INSERT INTO customer_databases (account_id, name) VALUES ($1, $2) RETURNING *;

-- name: GetCustomerDatabase :one
SELECT * FROM customer_databases WHERE id = $1;

-- name: ListCustomerDatabases :many
SELECT * FROM customer_databases WHERE account_id = $1 ORDER BY name;

-- name: CountCustomerDatabases :one
SELECT count(*)::int FROM customer_databases WHERE account_id = $1;

-- name: CountCustomerDatabaseObjects :one
-- Databases and users together (account deletion checks for leftovers).
SELECT ((SELECT count(*) FROM customer_databases d WHERE d.account_id = $1)
      + (SELECT count(*) FROM customer_db_users u WHERE u.account_id = $1))::int;

-- name: SetCustomerDatabaseSize :exec
UPDATE customer_databases SET size_bytes = $2, size_checked_at = now() WHERE id = $1;

-- name: DeleteCustomerDatabase :exec
DELETE FROM customer_databases WHERE id = $1;

-- name: CreateCustomerDbUser :one
INSERT INTO customer_db_users (account_id, name) VALUES ($1, $2) RETURNING *;

-- name: GetCustomerDbUser :one
SELECT * FROM customer_db_users WHERE id = $1;

-- name: ListCustomerDbUsers :many
SELECT * FROM customer_db_users WHERE account_id = $1 ORDER BY name;

-- name: CountCustomerDbUsers :one
SELECT count(*)::int FROM customer_db_users WHERE account_id = $1;

-- name: DeleteCustomerDbUser :exec
DELETE FROM customer_db_users WHERE id = $1;

-- name: ListCustomerDbGrants :many
-- Every grant in the account, with both names.
SELECT g.db_id, g.db_user_id, g.privileges, d.name AS db_name, u.name AS user_name
FROM customer_db_grants g
JOIN customer_databases d ON d.id = g.db_id
JOIN customer_db_users u ON u.id = g.db_user_id
WHERE d.account_id = $1
ORDER BY d.name, u.name;

-- name: UpsertCustomerDbGrant :exec
INSERT INTO customer_db_grants (db_id, db_user_id, privileges) VALUES ($1, $2, $3)
ON CONFLICT (db_id, db_user_id) DO UPDATE SET privileges = EXCLUDED.privileges;

-- name: DeleteCustomerDbGrant :exec
DELETE FROM customer_db_grants WHERE db_id = $1 AND db_user_id = $2;
