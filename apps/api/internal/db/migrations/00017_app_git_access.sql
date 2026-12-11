-- +goose Up
-- Phase 2b step 8 (PLAN P2-D5, P2-D6): deploy keys for private repositories,
-- the Git server's pinned host key, and push-to-deploy webhooks. Keys and
-- secrets are sealed with the keyring (bound to the app); the public half of
-- the deploy key is shown to the customer.
ALTER TABLE apps
  ADD COLUMN deploy_key_sealed     bytea,
  ADD COLUMN deploy_key_public     text CHECK (deploy_key_public IS NULL OR length(deploy_key_public) <= 200),
  ADD COLUMN deploy_key_created_at timestamptz,
  ADD COLUMN git_host_key          text CHECK (git_host_key IS NULL OR length(git_host_key) <= 2048),
  ADD COLUMN webhook_secret_sealed bytea,
  ADD COLUMN webhook_created_at    timestamptz,
  ADD CONSTRAINT apps_deploy_key_whole CHECK ((deploy_key_sealed IS NULL) = (deploy_key_public IS NULL));

-- +goose Down
ALTER TABLE apps
  DROP CONSTRAINT apps_deploy_key_whole,
  DROP COLUMN webhook_created_at,
  DROP COLUMN webhook_secret_sealed,
  DROP COLUMN git_host_key,
  DROP COLUMN deploy_key_created_at,
  DROP COLUMN deploy_key_public,
  DROP COLUMN deploy_key_sealed;
