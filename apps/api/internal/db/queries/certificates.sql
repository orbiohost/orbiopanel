-- name: ListEdgeHosts :many
-- Every host name the edge proxy should serve, across all accounts: the
-- domains of sites that are not being deleted and of apps, in accounts that
-- are not being deleted. An app domain goes to its live release's port; an
-- app with no live release answers 503 (suspended).
SELECT d.id AS domain_id, d.name, d.redirect_to_primary,
  COALESCE((SELECT p.name FROM domains p WHERE p.site_id = s.id AND p.is_primary), '')::text AS primary_name,
  COALESCE(r.port, ap.port_a, a.container_port)::integer AS container_port,
  (a.desired_status = 'suspended' OR (ap.id IS NOT NULL AND r.port IS NULL))::boolean AS suspended,
  c.source AS cert_source, c.cert_pem, c.key_enc
FROM domains d
LEFT JOIN sites s ON s.id = d.site_id
LEFT JOIN apps ap ON ap.id = d.app_id
LEFT JOIN app_releases r ON r.id = ap.current_release_id AND r.status = 'live'
JOIN hosting_accounts a ON a.id = COALESCE(s.account_id, ap.account_id)
LEFT JOIN certificates c ON c.domain_id = d.id
WHERE (s.id IS NULL OR s.status <> 'deleting') AND a.desired_status <> 'deleted'
ORDER BY d.name;

-- name: LockEdge :exec
-- Serialises edge applies across workers (session-level advisory lock), so
-- an older host list can never overwrite a newer one.
SELECT pg_advisory_lock(7955462914);

-- name: UnlockEdge :exec
SELECT pg_advisory_unlock(7955462914);

-- name: RequestACMECertificates :many
-- Domains of the account's live sites and apps whose DNS points here (or
-- cannot be compared because the server's addresses are not configured) get
-- an ACME certificate request, unless they already have a certificate row.
INSERT INTO certificates (domain_id, source)
SELECT d.id, 'acme' FROM domains d
LEFT JOIN sites s ON s.id = d.site_id
LEFT JOIN apps ap ON ap.id = d.app_id
WHERE COALESCE(s.account_id, ap.account_id) = $1 AND (s.id IS NULL OR s.status <> 'deleting')
  AND d.dns_check ->> 'status' IN ('ok', 'unconfigured')
  AND NOT EXISTS (SELECT 1 FROM certificates c WHERE c.domain_id = d.id)
RETURNING domain_id;

-- name: RequestACMECertificate :one
-- (Re)requests an ACME certificate for one domain, replacing an uploaded one.
INSERT INTO certificates (domain_id, source) VALUES ($1, 'acme')
ON CONFLICT (domain_id) DO UPDATE SET
  source = 'acme', status = 'pending', requested_at = now(), checked_at = NULL,
  not_before = NULL, not_after = NULL, issuer = NULL, last_error = NULL, notified = NULL,
  cert_pem = NULL, key_enc = NULL, updated_at = now()
RETURNING *;

-- name: UploadCertificate :one
INSERT INTO certificates (domain_id, source, status, not_before, not_after, issuer, cert_pem, key_enc)
VALUES ($1, 'uploaded', $2, $3, $4, $5, $6, $7)
ON CONFLICT (domain_id) DO UPDATE SET
  source = 'uploaded', status = EXCLUDED.status, requested_at = now(), checked_at = NULL,
  not_before = EXCLUDED.not_before, not_after = EXCLUDED.not_after, issuer = EXCLUDED.issuer,
  last_error = NULL, notified = NULL, cert_pem = EXCLUDED.cert_pem, key_enc = EXCLUDED.key_enc, updated_at = now()
RETURNING *;

-- name: DeleteCertificate :exec
DELETE FROM certificates WHERE domain_id = $1;

-- name: GetCertificate :one
SELECT * FROM certificates WHERE domain_id = $1;

-- name: ListCertificatesForSite :many
SELECT c.* FROM certificates c JOIN domains d ON d.id = c.domain_id WHERE d.site_id = sqlc.arg(site_id)::uuid;

-- name: ListCertificatesToCheck :many
-- Certificates to compare with what the edge serves: one account's
-- (account_id set) or every account's, least recently checked first.
SELECT sqlc.embed(c), d.name, d.site_id, d.app_id, a.owner_id, a.name AS account_name
FROM certificates c
JOIN domains d ON d.id = c.domain_id
LEFT JOIN sites s ON s.id = d.site_id
LEFT JOIN apps ap ON ap.id = d.app_id
JOIN hosting_accounts a ON a.id = COALESCE(s.account_id, ap.account_id)
WHERE (sqlc.narg(account_id)::uuid IS NULL OR a.id = sqlc.narg(account_id))
  AND (s.id IS NULL OR s.status <> 'deleting') AND a.desired_status <> 'deleted'
ORDER BY c.checked_at NULLS FIRST, d.name
LIMIT 1000;

-- name: SetCertificateState :exec
UPDATE certificates
SET status = $2, not_before = $3, not_after = $4, issuer = $5, last_error = $6,
    notified = $7, checked_at = now(), updated_at = now()
WHERE domain_id = $1;

-- name: SetDomainRedirect :exec
UPDATE domains SET redirect_to_primary = $2 WHERE id = $1 AND NOT is_primary;
