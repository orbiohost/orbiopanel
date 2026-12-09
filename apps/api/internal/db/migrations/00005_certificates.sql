-- +goose Up
-- Phase 1a step 4: HTTPS certificates and redirects to the primary domain.

-- A redirecting domain sends visitors to its site's primary domain. The
-- primary itself never redirects.
ALTER TABLE domains ADD COLUMN redirect_to_primary boolean NOT NULL DEFAULT false;
ALTER TABLE domains ADD CONSTRAINT domains_primary_no_redirect CHECK (NOT (is_primary AND redirect_to_primary));

-- One row per domain that should be served over HTTPS. acme: Caddy obtains
-- and renews it; uploaded: the customer's own certificate and key.
CREATE TABLE certificates (
  domain_id     uuid PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
  source        text NOT NULL CHECK (source IN ('acme', 'uploaded')),
  -- What the edge serves, as last checked: pending (not yet), issued,
  -- failed (still not issued 15 minutes after the request), expiring (less
  -- than 14 days left), expired.
  status        text NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'issued', 'failed', 'expiring', 'expired')),
  requested_at  timestamptz NOT NULL DEFAULT now(),
  checked_at    timestamptz,
  not_before    timestamptz,
  not_after     timestamptz,
  issuer        text CHECK (length(issuer) <= 256),
  last_error    text CHECK (length(last_error) <= 500),
  -- The last problem the owner was told about, so each is notified once.
  notified      text CHECK (notified IN ('failed', 'expiring', 'expired')),
  -- Uploaded only: the PEM chain (public), and the private key sealed with
  -- the master key (AES-256-GCM, bound to the domain id).
  cert_pem      text CHECK (length(cert_pem) <= 32768),
  key_enc       bytea CHECK (length(key_enc) <= 32768),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  CHECK ((source = 'uploaded') = (cert_pem IS NOT NULL AND key_enc IS NOT NULL))
);
CREATE INDEX certificates_checked_idx ON certificates (checked_at NULLS FIRST);

GRANT SELECT, INSERT, UPDATE, DELETE ON certificates TO orbio_app;

-- +goose Down
DROP TABLE certificates;
ALTER TABLE domains DROP CONSTRAINT domains_primary_no_redirect;
ALTER TABLE domains DROP COLUMN redirect_to_primary;
