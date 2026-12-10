-- +goose Up
-- Phase 2a step 1: apps (PLAN §15, P2-D1). An app is a long-running process
-- built from a Git repository, run in its own container as the account's
-- uid. Releases are immutable builds kept in the account's home.

CREATE TABLE apps (
  id              uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id      uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  name            text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,30}[a-z0-9]$'),
  -- python and ruby arrive in Phase 2b.
  runtime         text NOT NULL CHECK (runtime IN ('node')),
  runtime_version text NOT NULL CHECK (runtime_version ~ '^[0-9]{1,2}(\.[0-9]{1,2})?$'),
  preset          text NOT NULL CHECK (preset ~ '^[a-z][a-z0-9-]{0,31}$'),
  -- https only in 2a; checked by validate.GitURL (no credentials, no local paths).
  git_url         text NOT NULL CHECK (length(git_url) BETWEEN 1 AND 512),
  git_branch      text NOT NULL CHECK (length(git_branch) BETWEEN 1 AND 100),
  -- The customer's own commands, run only inside their containers.
  build_cmd       text NOT NULL DEFAULT '' CHECK (length(build_cmd) <= 4096),
  release_cmd     text NOT NULL DEFAULT '' CHECK (length(release_cmd) <= 4096),
  start_cmd       text NOT NULL CHECK (length(start_cmd) BETWEEN 1 AND 4096),
  health_path     text NOT NULL DEFAULT '/' CHECK (health_path ~ '^/[!-~]{0,199}$'),
  limits          jsonb NOT NULL DEFAULT '{}'::jsonb,
  -- new: never deployed; deploying; running; failed: the last deploy failed
  -- (a previous release may still be serving); stopped.
  status          text NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'deploying', 'running', 'failed', 'stopped')),
  current_release_id uuid,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (account_id, name)
);

CREATE TABLE app_releases (
  id             uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  app_id         uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
  number         integer NOT NULL CHECK (number > 0),
  commit_sha     text CHECK (commit_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
  commit_message text NOT NULL DEFAULT '' CHECK (length(commit_message) <= 1000),
  status         text NOT NULL DEFAULT 'building' CHECK (status IN ('building', 'ready', 'failed', 'live', 'retired')),
  job_id         uuid REFERENCES jobs (id) ON DELETE SET NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  started_at     timestamptz,
  UNIQUE (app_id, number)
);
ALTER TABLE apps ADD CONSTRAINT apps_current_release_fk
  FOREIGN KEY (current_release_id) REFERENCES app_releases (id) ON DELETE SET NULL;

-- Environment variables, sealed with the keyring; values are never returned.
CREATE TABLE app_env (
  app_id       uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
  name         text NOT NULL CHECK (name ~ '^[A-Za-z_][A-Za-z0-9_]{0,127}$'),
  value_sealed bytea NOT NULL,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (app_id, name)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON apps, app_releases, app_env TO orbio_app;

-- +goose Down
DROP TABLE app_env;
ALTER TABLE apps DROP CONSTRAINT apps_current_release_fk;
DROP TABLE app_releases;
DROP TABLE apps;
