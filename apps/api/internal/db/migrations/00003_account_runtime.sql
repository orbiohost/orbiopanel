-- +goose Up
-- Phase 1a step 2: every hosting account gets an OpenLiteSpeed container,
-- published on its own loopback port (127.0.0.1 only; Caddy proxies to it).

CREATE SEQUENCE hosting_account_port_seq AS integer MINVALUE 30000 MAXVALUE 59999 NO CYCLE;
ALTER SEQUENCE hosting_account_port_seq OWNED BY hosting_accounts.container_port;
GRANT USAGE ON SEQUENCE hosting_account_port_seq TO orbio_app;

UPDATE hosting_accounts SET container_port = nextval('hosting_account_port_seq') WHERE container_port IS NULL;
ALTER TABLE hosting_accounts
  ALTER COLUMN container_port SET DEFAULT nextval('hosting_account_port_seq'),
  ALTER COLUMN container_port SET NOT NULL,
  DROP CONSTRAINT IF EXISTS hosting_accounts_container_port_check,
  ADD CONSTRAINT hosting_accounts_container_port_check CHECK (container_port BETWEEN 30000 AND 59999);

-- PHP version for new sites in the account ("8.4"); must be one the agent offers.
UPDATE hosting_accounts SET php_default = '8.4' WHERE php_default IS NULL;
ALTER TABLE hosting_accounts
  ALTER COLUMN php_default SET DEFAULT '8.4',
  ALTER COLUMN php_default SET NOT NULL,
  ADD CONSTRAINT hosting_accounts_php_default_check CHECK (php_default ~ '^[0-9]\.[0-9]$');

-- Docker state of the account's container as last seen by a job or the
-- reconcile job ("running", "exited", ...); NULL before the first apply.
ALTER TABLE hosting_accounts ADD COLUMN runtime_state text CHECK (length(runtime_state) <= 32);

-- +goose Down
ALTER TABLE hosting_accounts DROP COLUMN runtime_state;
ALTER TABLE hosting_accounts
  DROP CONSTRAINT hosting_accounts_php_default_check,
  ALTER COLUMN php_default DROP NOT NULL,
  ALTER COLUMN php_default DROP DEFAULT;
ALTER TABLE hosting_accounts
  ALTER COLUMN container_port DROP DEFAULT,
  ALTER COLUMN container_port DROP NOT NULL,
  DROP CONSTRAINT hosting_accounts_container_port_check,
  ADD CONSTRAINT hosting_accounts_container_port_check CHECK (container_port BETWEEN 20000 AND 59999);
UPDATE hosting_accounts SET container_port = NULL;
DROP SEQUENCE hosting_account_port_seq;
