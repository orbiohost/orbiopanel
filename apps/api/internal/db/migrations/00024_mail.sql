-- +goose Up
-- Phase 4: mail domains, mailboxes and aliases (PLAN §17). These rows are the
-- source of truth; the agent's lists for Postfix, Dovecot and Rspamd are
-- rebuilt from them in the same transaction as each change.

CREATE TABLE mail_domains (
  id              uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id      uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  -- Lower-case ASCII (punycode), checked by the API.
  name            text NOT NULL CHECK (length(name) BETWEEN 3 AND 253 AND name ~ '^[a-z0-9.-]+$'),
  -- Set once the customer has shown that the domain is theirs (its DNS says
  -- so, or an administrator added it). Until then the server does not accept
  -- mail for it: anyone could otherwise catch other customers' mail to a
  -- domain that is not theirs.
  verified_at     timestamptz,
  verify_token    text NOT NULL CHECK (verify_token ~ '^[a-z0-9]{20,64}$'),
  dkim_selector   text NOT NULL CHECK (dkim_selector ~ '^[a-z0-9]{1,32}$'),
  -- RSA private key, sealed with the keyring (AAD "mail_dkim:<id>").
  dkim_key_sealed bytea NOT NULL,
  -- The p= value of the DNS record.
  dkim_public     text NOT NULL CHECK (length(dkim_public) BETWEEN 300 AND 1000),
  created_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (account_id, name)
);
-- Claims that are not verified block nobody.
CREATE UNIQUE INDEX mail_domains_verified_idx ON mail_domains (name) WHERE verified_at IS NOT NULL;

CREATE TABLE mailboxes (
  id            uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  domain_id     uuid NOT NULL REFERENCES mail_domains (id) ON DELETE CASCADE,
  -- The part before the @.
  local         text NOT NULL CHECK (local ~ '^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$' AND local !~ '\.\.'),
  -- Argon2id, PHC form; only the mail server checks it.
  password_hash text NOT NULL CHECK (password_hash LIKE '$argon2id$%'),
  quota_mb      integer NOT NULL CHECK (quota_mb BETWEEN 1 AND 1048576),
  enabled       boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (domain_id, local)
);

CREATE TABLE mail_aliases (
  id           uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  domain_id    uuid NOT NULL REFERENCES mail_domains (id) ON DELETE CASCADE,
  -- '*' catches every address without a mailbox or alias of its own.
  local        text NOT NULL CHECK (local = '*' OR (local ~ '^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$' AND local !~ '\.\.')),
  destinations text[] NOT NULL CHECK (cardinality(destinations) BETWEEN 1 AND 20),
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (domain_id, local)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON mail_domains, mailboxes, mail_aliases TO orbio_app;

-- +goose Down
DROP TABLE mail_aliases;
DROP TABLE mailboxes;
DROP TABLE mail_domains;
