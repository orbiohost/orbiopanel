-- +goose Up
-- Phase 1b step 7: customer databases in MariaDB. The panel keeps what each
-- account should have; the agent creates it. Names are stored in full
-- (<account>_<name>), the same rule as the agent's. Passwords are never
-- stored: the API shows a new one once.

CREATE TABLE customer_databases (
  id               uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id       uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  name             text NOT NULL UNIQUE CHECK (name ~ '^[a-z][a-z0-9]{2,15}_[a-z0-9][a-z0-9_]{0,31}$'),
  -- Last size the agent reported (data + indexes).
  size_bytes       bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
  size_checked_at  timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX customer_databases_account_idx ON customer_databases (account_id);

CREATE TABLE customer_db_users (
  id          uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id  uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  name        text NOT NULL UNIQUE CHECK (name ~ '^[a-z][a-z0-9]{2,15}_[a-z0-9][a-z0-9_]{0,31}$'),
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX customer_db_users_account_idx ON customer_db_users (account_id);

-- A user's access to a database; no row means no access. Both sides belong
-- to the same account (checked by the API; the agent refuses otherwise).
CREATE TABLE customer_db_grants (
  db_id       uuid NOT NULL REFERENCES customer_databases (id) ON DELETE CASCADE,
  db_user_id  uuid NOT NULL REFERENCES customer_db_users (id) ON DELETE CASCADE,
  privileges  text NOT NULL CHECK (privileges IN ('all', 'read_only')),
  PRIMARY KEY (db_id, db_user_id)
);
CREATE INDEX customer_db_grants_user_idx ON customer_db_grants (db_user_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON customer_databases, customer_db_users, customer_db_grants TO orbio_app;

-- +goose Down
DROP TABLE customer_db_grants;
DROP TABLE customer_db_users;
DROP TABLE customer_databases;
