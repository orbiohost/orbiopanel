-- +goose Up
-- Phase 5: packages, the limits that hosting accounts are sold with.
CREATE TABLE packages (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
  -- The shape is internal/limits.Limits.
  limits     jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(limits) = 'object'),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX packages_name_idx ON packages (lower(name));

-- hosting_accounts.limits stays what is checked everywhere; it is a copy of
-- the package's, written in the same transaction as any change to either.
ALTER TABLE hosting_accounts ADD COLUMN package_id uuid REFERENCES packages (id) ON DELETE RESTRICT;
CREATE INDEX hosting_accounts_package_idx ON hosting_accounts (package_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON packages TO orbio_app;

-- +goose Down
ALTER TABLE hosting_accounts DROP COLUMN package_id;
DROP TABLE packages;
