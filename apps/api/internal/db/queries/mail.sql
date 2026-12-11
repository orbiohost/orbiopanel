-- LockMail serialises mail changes: each one sends the whole state to the
-- agent, so two must not overtake each other. Held until the transaction ends.
-- name: LockMail :exec
SELECT pg_advisory_xact_lock(7304001);

-- MailStateDomains is what the server should accept mail for: verified
-- domains of accounts that are not being deleted.
-- name: MailStateDomains :many
SELECT d.id, d.name, d.dkim_selector, d.dkim_key_sealed, a.name AS account, a.linux_uid, (a.desired_status = 'active')::boolean AS active
FROM mail_domains d JOIN hosting_accounts a ON a.id = d.account_id
WHERE d.verified_at IS NOT NULL AND a.desired_status <> 'deleted'
ORDER BY d.name;

-- name: MailStateMailboxes :many
SELECT m.domain_id, m.local, m.password_hash, m.quota_mb, m.enabled
FROM mailboxes m JOIN mail_domains d ON d.id = m.domain_id
WHERE d.verified_at IS NOT NULL
ORDER BY m.domain_id, m.local;

-- name: MailStateAliases :many
SELECT l.domain_id, l.local, l.destinations
FROM mail_aliases l JOIN mail_domains d ON d.id = l.domain_id
WHERE d.verified_at IS NOT NULL
ORDER BY l.domain_id, l.local;

-- name: CountMailDomains :one
SELECT count(*) FROM mail_domains WHERE account_id = @account_id;

-- name: ListMailDomains :many
SELECT d.*, (SELECT count(*) FROM mailboxes m WHERE m.domain_id = d.id)::int AS mailboxes,
       (SELECT count(*) FROM mail_aliases l WHERE l.domain_id = d.id)::int AS aliases
FROM mail_domains d WHERE d.account_id = @account_id ORDER BY d.name;

-- name: GetMailDomain :one
SELECT * FROM mail_domains WHERE id = @id;

-- name: CreateMailDomain :one
INSERT INTO mail_domains (id, account_id, name, verified_at, verify_token, dkim_selector, dkim_key_sealed, dkim_public)
VALUES (@id, @account_id, @name, @verified_at, @verify_token, @dkim_selector, @dkim_key_sealed, @dkim_public)
RETURNING *;

-- name: SetMailDomainVerified :one
UPDATE mail_domains SET verified_at = now() WHERE id = @id AND verified_at IS NULL RETURNING *;

-- name: DeleteMailDomain :exec
DELETE FROM mail_domains WHERE id = @id;

-- MailNameHeldByOther: whether another account has the name, a parent of it
-- or a name below it as a site, an app or a DNS zone, or has verified it.
-- name: MailNameHeldByOther :one
SELECT (
  EXISTS (SELECT 1 FROM domains x JOIN sites s ON s.id = x.site_id WHERE s.account_id <> @account_id
          AND (x.name = @name::text OR @name::text LIKE ('%.' || x.name)))
  OR EXISTS (SELECT 1 FROM dns_zones z WHERE z.account_id <> @account_id
          AND (z.name = @name::citext OR @name::citext LIKE ('%.' || z.name)))
  OR EXISTS (SELECT 1 FROM mail_domains m WHERE m.account_id <> @account_id AND m.verified_at IS NOT NULL AND m.name = @name::text)
)::boolean AS held;

-- name: CountAccountMailboxes :one
SELECT count(*) FROM mailboxes m JOIN mail_domains d ON d.id = m.domain_id WHERE d.account_id = @account_id;

-- name: CountAccountMailAliases :one
SELECT count(*) FROM mail_aliases l JOIN mail_domains d ON d.id = l.domain_id WHERE d.account_id = @account_id;

-- name: ListMailboxes :many
SELECT * FROM mailboxes WHERE domain_id = @domain_id ORDER BY local;

-- name: GetMailbox :one
SELECT * FROM mailboxes WHERE id = @id;

-- name: CreateMailbox :one
INSERT INTO mailboxes (domain_id, local, password_hash, quota_mb) VALUES (@domain_id, @local, @password_hash, @quota_mb) RETURNING *;

-- name: UpdateMailbox :one
UPDATE mailboxes SET password_hash = coalesce(sqlc.narg('password_hash'), password_hash), quota_mb = @quota_mb, enabled = @enabled, updated_at = now()
WHERE id = @id RETURNING *;

-- name: DeleteMailbox :exec
DELETE FROM mailboxes WHERE id = @id;

-- name: ListMailAliases :many
SELECT * FROM mail_aliases WHERE domain_id = @domain_id ORDER BY local;

-- name: GetMailAlias :one
SELECT * FROM mail_aliases WHERE id = @id;

-- name: CreateMailAlias :one
INSERT INTO mail_aliases (domain_id, local, destinations) VALUES (@domain_id, @local, @destinations) RETURNING *;

-- name: UpdateMailAlias :one
UPDATE mail_aliases SET destinations = @destinations WHERE id = @id RETURNING *;

-- name: DeleteMailAlias :exec
DELETE FROM mail_aliases WHERE id = @id;
