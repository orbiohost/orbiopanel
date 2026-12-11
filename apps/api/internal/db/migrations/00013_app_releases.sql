-- +goose Up
-- Phase 2a step 3: rollback and pruning. The newest five built releases
-- keep their folders; older ones are removed and marked pruned (P2-D4).
ALTER TABLE app_releases DROP CONSTRAINT app_releases_status_check;
ALTER TABLE app_releases ADD CONSTRAINT app_releases_status_check
  CHECK (status IN ('building', 'ready', 'failed', 'live', 'retired', 'pruned'));

-- A sealed value is the 8 KiB plaintext plus the keyring's header and tag.
ALTER TABLE app_env ADD CONSTRAINT app_env_value_size CHECK (octet_length(value_sealed) <= 8400);

-- +goose Down
ALTER TABLE app_env DROP CONSTRAINT app_env_value_size;
UPDATE app_releases SET status = 'retired' WHERE status = 'pruned';
ALTER TABLE app_releases DROP CONSTRAINT app_releases_status_check;
ALTER TABLE app_releases ADD CONSTRAINT app_releases_status_check
  CHECK (status IN ('building', 'ready', 'failed', 'live', 'retired'));
