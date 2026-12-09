-- +goose Up
-- Phase 1a: hosting accounts. One row = one Linux user (h_<name>) on the server.
-- The database is the desired state; the worker makes the server match it.

-- Account uids. Must match the agent's --account-uid-min/max (default 20000..59999).
CREATE SEQUENCE hosting_account_uid_seq AS integer MINVALUE 20000 MAXVALUE 59999 NO CYCLE;

CREATE TABLE hosting_accounts (
  id              uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  owner_id        uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
  name            text NOT NULL UNIQUE CHECK (name ~ '^[a-z][a-z0-9]{2,15}$'),
  linux_uid       integer NOT NULL UNIQUE DEFAULT nextval('hosting_account_uid_seq')
                    CHECK (linux_uid BETWEEN 20000 AND 59999),
  status          text NOT NULL DEFAULT 'provisioning'
                    CHECK (status IN ('provisioning', 'active', 'suspended', 'deleting', 'error')),
  -- What the account should be once the current job finishes; lets a failed
  -- job be retried towards the right state.
  desired_status  text NOT NULL DEFAULT 'active' CHECK (desired_status IN ('active', 'suspended', 'deleted')),
  last_error      text CHECK (length(last_error) <= 500),
  php_default     text,
  limits          jsonb NOT NULL DEFAULT '{}'::jsonb,
  container_port  integer UNIQUE CHECK (container_port BETWEEN 20000 AND 59999),
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);
ALTER SEQUENCE hosting_account_uid_seq OWNED BY hosting_accounts.linux_uid;
CREATE INDEX hosting_accounts_owner_idx ON hosting_accounts (owner_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON hosting_accounts TO orbio_app;
GRANT USAGE ON SEQUENCE hosting_account_uid_seq TO orbio_app;

-- +goose Down
DROP TABLE hosting_accounts;
