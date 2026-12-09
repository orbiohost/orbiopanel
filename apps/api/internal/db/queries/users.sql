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
