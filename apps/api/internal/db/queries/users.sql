-- name: CreateUser :one
INSERT INTO users (email, name, role, parent_id, password_hash, password_changed_at)
VALUES (sqlc.arg(email), sqlc.arg(name), sqlc.arg(role), sqlc.narg(parent_id), sqlc.narg(password_hash)::text,
        CASE WHEN sqlc.narg(password_hash)::text IS NULL THEN NULL ELSE now() END)
RETURNING *;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = $1;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: CountAdmins :one
SELECT count(*) FROM users WHERE role = 'admin' AND status = 'active';

-- name: UpdateUserProfile :one
UPDATE users
SET name = coalesce(sqlc.narg(name), name),
    locale = coalesce(sqlc.narg(locale), locale),
    theme = coalesce(sqlc.narg(theme), theme),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetUserPassword :exec
UPDATE users
SET password_hash = $2, password_changed_at = now(), failed_logins = 0, locked_until = NULL, updated_at = now()
WHERE id = $1;

-- name: RecordLoginFailure :one
-- Increments the failure counter and, from the 5th consecutive failure,
-- locks the account with exponential backoff: 1, 2, 4 ... capped at 60 minutes.
UPDATE users
SET failed_logins = failed_logins + 1,
    locked_until = CASE
      WHEN failed_logins + 1 >= 5
        THEN now() + make_interval(mins => least(60, power(2, least(failed_logins + 1 - 5, 6))::int))
      ELSE locked_until
    END,
    updated_at = now()
WHERE id = $1
RETURNING failed_logins, locked_until;

-- name: ResetLoginFailures :exec
UPDATE users SET failed_logins = 0, locked_until = NULL WHERE id = $1 AND (failed_logins <> 0 OR locked_until IS NOT NULL);

-- name: ListUsers :many
-- Every user for admins (reseller is null), or a reseller's own users.
SELECT sqlc.embed(u), coalesce(p.name, '')::text AS reseller_name,
       (SELECT count(*) FROM hosting_accounts a WHERE a.owner_id = u.id) AS accounts,
       (SELECT count(*) FROM users c WHERE c.parent_id = u.id) AS users,
       (EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
        OR EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id))::boolean AS two_factor,
       coalesce((SELECT l.created_at FROM login_events l WHERE l.user_id = u.id AND l.result = 'success'
        ORDER BY l.id DESC LIMIT 1), 'epoch')::timestamptz AS last_login
FROM users u LEFT JOIN users p ON p.id = u.parent_id
WHERE sqlc.narg(reseller)::uuid IS NULL OR u.parent_id = sqlc.narg(reseller)::uuid
ORDER BY lower(u.name), u.id;

-- name: LockUserChanges :exec
-- Changes to users take turns, so that two admins cannot disable or demote
-- each other at the same moment and leave the panel without one.
SELECT pg_advisory_xact_lock(7305001);

-- name: CountOtherAdmins :one
SELECT count(*) FROM users WHERE role = 'admin' AND status = 'active' AND password_hash IS NOT NULL AND id <> $1;

-- name: CountChildUsers :one
SELECT count(*) FROM users WHERE parent_id = $1::uuid;

-- name: UpdateUser :one
UPDATE users SET name = $2, role = $3, parent_id = $4, updated_at = now() WHERE id = $1 RETURNING *;

-- name: SetUserStatus :one
UPDATE users SET status = $2, failed_logins = 0, locked_until = NULL, updated_at = now() WHERE id = $1 RETURNING *;

-- name: SetUserLocale :exec
UPDATE users SET locale = $2 WHERE id = $1;

-- name: DeleteWebAuthnCredentialsOfUser :exec
DELETE FROM webauthn_credentials WHERE user_id = $1;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = $1;
