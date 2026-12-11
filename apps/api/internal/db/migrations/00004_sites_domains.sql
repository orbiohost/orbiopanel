-- +goose Up
-- Phase 1a step 3: sites and their domains. Each site is one OpenLiteSpeed
-- vhost in its account's container; the account's apply job writes them all.

CREATE TABLE sites (
  id           uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id   uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  -- Relative to the account home; same rule as the agent's ValidDocRoot.
  doc_root     text NOT NULL CHECK (length(doc_root) BETWEEN 1 AND 255
                 AND doc_root ~ '^[A-Za-z0-9_-][A-Za-z0-9._-]*(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$'),
  -- NULL serves static files only.
  php_version  text CHECK (php_version ~ '^[0-9]\.[0-9]$'),
  -- provisioning: waiting for the account's apply job; deleting: removed from
  -- the server by the next apply, then the row goes.
  status       text NOT NULL DEFAULT 'provisioning'
                 CHECK (status IN ('provisioning', 'active', 'deleting', 'error')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sites_account_idx ON sites (account_id);

CREATE TABLE domains (
  id              uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  site_id         uuid NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
  -- Lower-case ASCII; internationalised names are stored in punycode.
  name            text NOT NULL UNIQUE CHECK (length(name) BETWEEN 3 AND 253 AND name ~ '^[a-z0-9.-]+$'),
  is_primary      boolean NOT NULL DEFAULT false,
  -- Last A/AAAA check: {status, a, aaaa, expected, error}.
  dns_check       jsonb,
  dns_checked_at  timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX domains_site_idx ON domains (site_id);
CREATE UNIQUE INDEX domains_one_primary ON domains (site_id) WHERE is_primary;

GRANT SELECT, INSERT, UPDATE, DELETE ON sites, domains TO orbio_app;

-- +goose Down
DROP TABLE domains;
DROP TABLE sites;
