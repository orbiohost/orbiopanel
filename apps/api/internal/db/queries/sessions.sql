-- name: CreateSession :one
INSERT INTO sessions (user_id, token_hash, state, expires_at, ip, user_agent, reauth_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetSessionByTokenHash :one
SELECT s.*, u.role, u.status AS user_status, u.email, u.name, u.locale, u.theme
FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now();

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = now() WHERE id = $1 AND revoked_at IS NULL;

-- name: SetSessionReauth :exec
UPDATE sessions SET reauth_at = now() WHERE id = $1 AND revoked_at IS NULL;

-- name: RevokeSession :one
UPDATE sessions SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL RETURNING token_hash;

-- name: RevokeUserSession :one
UPDATE sessions SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL RETURNING token_hash;

-- name: RevokeOtherUserSessions :many
UPDATE sessions SET revoked_at = now()
WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL
RETURNING token_hash;

-- name: RevokeAllUserSessions :many
UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL RETURNING token_hash;

-- name: ListActiveUserSessions :many
SELECT id, state, created_at, last_seen_at, expires_at, ip, user_agent
FROM sessions
WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now() AND state = 'active'
ORDER BY last_seen_at DESC;

-- name: InsertLoginEvent :exec
INSERT INTO login_events (user_id, email_attempted, ip, user_agent, method, result)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListLoginEvents :many
SELECT * FROM login_events
WHERE user_id = sqlc.arg(user_id)::uuid AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before)::uuid)
ORDER BY id DESC
LIMIT sqlc.arg(lim);

-- name: CreatePasswordResetToken :exec
INSERT INTO password_reset_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3);

-- name: ConsumePasswordResetToken :one
UPDATE password_reset_tokens SET used_at = now()
WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
RETURNING user_id;

-- name: InvalidatePasswordResetTokens :exec
UPDATE password_reset_tokens SET used_at = now() WHERE user_id = $1 AND used_at IS NULL;

-- name: PeekPasswordResetToken :one
SELECT user_id FROM password_reset_tokens
WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now();
