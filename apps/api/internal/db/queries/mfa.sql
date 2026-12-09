-- name: GetTOTP :one
SELECT * FROM user_totp WHERE user_id = $1;

-- name: UpsertPendingTOTP :exec
-- Starting setup again replaces any unconfirmed secret; a confirmed one is never overwritten here.
INSERT INTO user_totp (user_id, secret_enc) VALUES ($1, $2)
ON CONFLICT (user_id) DO UPDATE SET secret_enc = excluded.secret_enc, created_at = now(), last_used_step = NULL
WHERE user_totp.confirmed_at IS NULL;

-- name: ConfirmTOTP :execrows
UPDATE user_totp SET confirmed_at = now(), last_used_step = $2
WHERE user_id = $1 AND confirmed_at IS NULL;

-- name: ConsumeTOTPStep :execrows
-- Succeeds only if this time step is newer than the last one used (replay protection).
UPDATE user_totp SET last_used_step = $2
WHERE user_id = $1 AND confirmed_at IS NOT NULL AND (last_used_step IS NULL OR last_used_step < $2);

-- name: DeleteTOTP :exec
DELETE FROM user_totp WHERE user_id = $1;

-- name: DeleteBackupCodes :exec
DELETE FROM backup_codes WHERE user_id = $1;

-- name: InsertBackupCode :exec
INSERT INTO backup_codes (user_id, code_hash) VALUES ($1, $2);

-- name: ConsumeBackupCode :execrows
UPDATE backup_codes SET used_at = now()
WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL;

-- name: CountUnusedBackupCodes :one
SELECT count(*) FROM backup_codes WHERE user_id = $1 AND used_at IS NULL;

-- name: ListWebAuthnCredentials :many
SELECT * FROM webauthn_credentials WHERE user_id = $1 ORDER BY created_at;

-- name: GetWebAuthnCredentialByCredentialID :one
SELECT * FROM webauthn_credentials WHERE credential_id = $1;

-- name: InsertWebAuthnCredential :one
INSERT INTO webauthn_credentials (user_id, credential_id, credential, aaguid, backup_eligible, backup_state, name)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: UpdateWebAuthnCredentialUse :exec
UPDATE webauthn_credentials SET credential = $2, backup_state = $3, last_used_at = now() WHERE id = $1;

-- name: RenameWebAuthnCredential :execrows
UPDATE webauthn_credentials SET name = $3 WHERE id = $1 AND user_id = $2;

-- name: DeleteWebAuthnCredential :execrows
DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2;

-- name: CountWebAuthnCredentials :one
SELECT count(*) FROM webauthn_credentials WHERE user_id = $1;
