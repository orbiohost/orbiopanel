-- +goose Up
-- Phase 3 step 4: where backups go (PLAN P3-D10). One destination for the
-- whole server, set by an administrator: the local backup folder or an
-- S3-compatible bucket. The secret key is sealed with the keyring.
CREATE TABLE backup_destination (
  id                boolean PRIMARY KEY DEFAULT true CHECK (id),
  kind              text NOT NULL DEFAULT 'local' CHECK (kind IN ('local', 's3')),
  s3_endpoint       text NOT NULL DEFAULT '' CHECK (length(s3_endpoint) <= 260),
  s3_bucket         text NOT NULL DEFAULT '' CHECK (length(s3_bucket) <= 63),
  s3_prefix         text NOT NULL DEFAULT '' CHECK (length(s3_prefix) <= 520),
  s3_region         text NOT NULL DEFAULT '' CHECK (length(s3_region) <= 32),
  s3_access_key_id  text NOT NULL DEFAULT '' CHECK (length(s3_access_key_id) <= 256),
  s3_secret_sealed  bytea,
  s3_insecure_http  boolean NOT NULL DEFAULT false,
  CHECK (kind = 'local' OR (s3_endpoint <> '' AND s3_bucket <> '' AND s3_access_key_id <> '' AND s3_secret_sealed IS NOT NULL)),
  updated_at        timestamptz NOT NULL DEFAULT now()
);
INSERT INTO backup_destination DEFAULT VALUES;

-- Which destination each snapshot is in: 'local' or s3:<endpoint>/<bucket>[/<prefix>].
-- Only the current destination's snapshots are listed and restorable.
ALTER TABLE backup_snapshots ADD COLUMN destination text NOT NULL DEFAULT 'local' CHECK (length(destination) BETWEEN 1 AND 900);
CREATE INDEX backup_snapshots_destination_idx ON backup_snapshots (account_id, destination, created_at DESC);

GRANT SELECT, UPDATE ON backup_destination TO orbio_app;

-- +goose Down
DROP INDEX backup_snapshots_destination_idx;
ALTER TABLE backup_snapshots DROP COLUMN destination;
DROP TABLE backup_destination;
