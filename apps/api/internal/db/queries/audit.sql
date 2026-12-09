-- name: AuditLockChain :exec
-- Serialises audit writers for the duration of the transaction so the hash chain stays linear.
SELECT pg_advisory_xact_lock(7243100001);

-- name: AuditLastHash :one
SELECT hash FROM audit_log ORDER BY id DESC LIMIT 1;

-- name: AuditInsert :one
INSERT INTO audit_log (at, actor_user_id, actor_ip, request_id, action, target_type, target_id, result, metadata, prev_hash, hash)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING id;

-- name: AuditListByActor :many
SELECT id, at, action, target_type, target_id, result, actor_ip
FROM audit_log
WHERE actor_user_id = sqlc.arg(actor_user_id)::uuid AND (sqlc.narg(before)::bigint IS NULL OR id < sqlc.narg(before)::bigint)
ORDER BY id DESC
LIMIT sqlc.arg(lim);

-- name: AuditScan :many
SELECT * FROM audit_log WHERE id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(lim);
