-- +goose Up
-- Phase 5: resellers make packages and hosting accounts of their own.

-- NULL: the server's packages, managed by administrators. Otherwise the
-- reseller whose package it is; nobody else can see or use it.
ALTER TABLE packages ADD COLUMN owner_id uuid REFERENCES users (id) ON DELETE CASCADE;
DROP INDEX packages_name_idx;
CREATE UNIQUE INDEX packages_name_idx ON packages (coalesce(owner_id, '00000000-0000-0000-0000-000000000000'), lower(name));

-- What a reseller may give out (internal/limits.Allowance); NULL: nothing.
ALTER TABLE users ADD COLUMN reseller_limits jsonb CHECK (jsonb_typeof(reseller_limits) = 'object');

-- True while an administrator has the account suspended: its reseller can
-- then neither resume nor delete it. Until now only administrators could.
ALTER TABLE hosting_accounts ADD COLUMN held boolean NOT NULL DEFAULT false;
UPDATE hosting_accounts SET held = true WHERE desired_status = 'suspended';

-- +goose Down
ALTER TABLE hosting_accounts DROP COLUMN held;
ALTER TABLE users DROP COLUMN reseller_limits;
UPDATE hosting_accounts SET package_id = NULL WHERE package_id IN (SELECT id FROM packages WHERE owner_id IS NOT NULL);
DELETE FROM packages WHERE owner_id IS NOT NULL;
DROP INDEX packages_name_idx;
ALTER TABLE packages DROP COLUMN owner_id;
CREATE UNIQUE INDEX packages_name_idx ON packages (lower(name));
