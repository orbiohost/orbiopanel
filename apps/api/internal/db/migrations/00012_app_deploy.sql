-- +goose Up
-- Phase 2a step 2: deploys. A domain points to a site or to an app; each
-- app has two loopback ports and a new release starts on the one the live
-- release is not using, so both run during the switch (P2-D4).

ALTER TABLE domains ALTER COLUMN site_id DROP NOT NULL;
ALTER TABLE domains ADD COLUMN app_id uuid REFERENCES apps (id) ON DELETE CASCADE;
ALTER TABLE domains ADD CONSTRAINT domains_site_or_app CHECK ((site_id IS NULL) <> (app_id IS NULL));
ALTER TABLE domains ADD CONSTRAINT domains_app_not_primary CHECK (app_id IS NULL OR (NOT is_primary AND NOT redirect_to_primary));
CREATE INDEX domains_app_idx ON domains (app_id) WHERE app_id IS NOT NULL;

-- Taken from the account port sequence, so they never collide with a site
-- container's port.
ALTER TABLE apps
  ADD COLUMN port_a integer NOT NULL UNIQUE DEFAULT nextval('hosting_account_port_seq') CHECK (port_a BETWEEN 30000 AND 59999),
  ADD COLUMN port_b integer NOT NULL UNIQUE DEFAULT nextval('hosting_account_port_seq') CHECK (port_b BETWEEN 30000 AND 59999);

ALTER TABLE app_releases
  ADD COLUMN port integer CHECK (port BETWEEN 30000 AND 59999),
  -- Why a release failed, for the panel (an error code or a short text).
  ADD COLUMN error text CHECK (length(error) <= 500),
  ADD COLUMN finished_at timestamptz;
CREATE INDEX app_releases_app_idx ON app_releases (app_id, number DESC);

-- +goose Down
DROP INDEX app_releases_app_idx;
ALTER TABLE app_releases DROP COLUMN finished_at, DROP COLUMN error, DROP COLUMN port;
ALTER TABLE apps DROP COLUMN port_b, DROP COLUMN port_a;
DELETE FROM domains WHERE app_id IS NOT NULL;
DROP INDEX domains_app_idx;
ALTER TABLE domains DROP CONSTRAINT domains_app_not_primary;
ALTER TABLE domains DROP CONSTRAINT domains_site_or_app;
ALTER TABLE domains DROP COLUMN app_id;
ALTER TABLE domains ALTER COLUMN site_id SET NOT NULL;
