-- +goose Up
-- Orbiopanel Phase 0 schema. Runs as orbio_migrate (schema owner).
-- The application connects as orbio_app, which gets DML only, granted per table below.

CREATE EXTENSION IF NOT EXISTS citext;

-- Time-ordered UUIDs (RFC 9562 v7). PostgreSQL 18 has uuidv7() built in;
-- this function keeps us on 17 without a dependency.
-- +goose StatementBegin
CREATE FUNCTION orbio_uuidv7() RETURNS uuid
LANGUAGE sql VOLATILE PARALLEL SAFE AS $$
  SELECT encode(
    set_bit(
      set_bit(
        overlay(uuid_send(gen_random_uuid())
                placing substring(int8send(floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint) FROM 3)
                FROM 1 FOR 6),
        52, 1),
      53, 1),
    'hex')::uuid
$$;
-- +goose StatementEnd

CREATE TABLE users (
  id                  uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  email               citext NOT NULL UNIQUE CHECK (length(email) <= 254),
  name                text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  role                text NOT NULL CHECK (role IN ('admin', 'reseller', 'user')),
  parent_id           uuid REFERENCES users (id) ON DELETE RESTRICT,
  password_hash       text,
  status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
  locale              text NOT NULL DEFAULT 'en' CHECK (locale IN ('en', 'hi')),
  theme               text NOT NULL DEFAULT 'system' CHECK (theme IN ('light', 'dark', 'system')),
  failed_logins       integer NOT NULL DEFAULT 0,
  locked_until        timestamptz,
  password_changed_at timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX users_parent_id_idx ON users (parent_id);

CREATE TABLE user_totp (
  user_id        uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  secret_enc     bytea NOT NULL,      -- AES-256-GCM envelope, see internal/crypto
  confirmed_at   timestamptz,
  last_used_step bigint,              -- prevents replaying a code within its window
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE webauthn_credentials (
  id               uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  user_id          uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  credential_id    bytea NOT NULL UNIQUE,
  credential       jsonb NOT NULL,   -- go-webauthn Credential record: public key, flags, sign count, transports
  aaguid           bytea NOT NULL,   -- authenticator model, for display
  backup_eligible  boolean NOT NULL DEFAULT false,
  backup_state     boolean NOT NULL DEFAULT false,  -- true = synced passkey
  name             text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
  created_at       timestamptz NOT NULL DEFAULT now(),
  last_used_at     timestamptz
);
CREATE INDEX webauthn_credentials_user_idx ON webauthn_credentials (user_id);

CREATE TABLE backup_codes (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  code_hash  bytea NOT NULL,          -- HMAC-SHA256 with a key derived from the master key
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX backup_codes_user_idx ON backup_codes (user_id);

CREATE TABLE sessions (
  id           uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  token_hash   bytea NOT NULL UNIQUE, -- SHA-256 of the cookie token; the token itself is never stored
  state        text NOT NULL CHECK (state IN ('mfa_pending', 'active')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,  -- absolute lifetime
  reauth_at    timestamptz,           -- last step-up re-authentication
  ip           inet,
  user_agent   text NOT NULL DEFAULT '' CHECK (length(user_agent) <= 512),
  revoked_at   timestamptz
);
CREATE INDEX sessions_user_idx ON sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE login_events (
  id              uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  user_id         uuid REFERENCES users (id) ON DELETE SET NULL,
  email_attempted citext NOT NULL DEFAULT '',
  ip              inet,
  user_agent      text NOT NULL DEFAULT '',
  method          text NOT NULL CHECK (method IN ('password', 'passkey', 'totp', 'backup_code')),
  result          text NOT NULL CHECK (result IN ('success', 'mfa_required', 'bad_credentials', 'bad_mfa', 'locked', 'disabled', 'rate_limited')),
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX login_events_user_idx ON login_events (user_id, id DESC);

CREATE TABLE password_reset_tokens (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  token_hash bytea NOT NULL UNIQUE,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- Append-only audit log with a SHA-256 hash chain (see internal/audit).
CREATE TABLE audit_log (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at            timestamptz NOT NULL DEFAULT now(),
  actor_user_id uuid,                 -- no FK: entries must survive user deletion
  actor_ip      inet,
  request_id    text NOT NULL DEFAULT '',
  action        text NOT NULL,
  target_type   text NOT NULL DEFAULT '',
  target_id     text NOT NULL DEFAULT '',
  result        text NOT NULL CHECK (result IN ('success', 'denied', 'error')),
  metadata      jsonb NOT NULL DEFAULT '{}',
  prev_hash     bytea NOT NULL,
  hash          bytea NOT NULL
);
CREATE INDEX audit_log_actor_idx ON audit_log (actor_user_id, id DESC);

-- +goose StatementBegin
CREATE FUNCTION audit_log_reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'audit_log is append-only';
END
$$;
-- +goose StatementEnd
CREATE TRIGGER audit_log_no_update_delete BEFORE UPDATE OR DELETE ON audit_log
  FOR EACH ROW EXECUTE FUNCTION audit_log_reject_change();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
  FOR EACH STATEMENT EXECUTE FUNCTION audit_log_reject_change();

CREATE TABLE jobs (
  id          uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  kind        text NOT NULL,
  status      text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
  progress    integer NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100),
  error       text,
  created_at  timestamptz NOT NULL DEFAULT now(),
  started_at  timestamptz,
  finished_at timestamptz
);
CREATE INDEX jobs_owner_idx ON jobs (owner_id, id DESC);

CREATE TABLE job_logs (
  id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  job_id uuid NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
  at     timestamptz NOT NULL DEFAULT now(),
  level  text NOT NULL CHECK (level IN ('info', 'warn', 'error')),
  line   text NOT NULL CHECK (length(line) <= 4096)
);
CREATE INDEX job_logs_job_idx ON job_logs (job_id, id);

CREATE TABLE notifications (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  kind       text NOT NULL,
  title      text NOT NULL,
  body       text NOT NULL DEFAULT '',
  link       text,
  read_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_user_idx ON notifications (user_id, id DESC);

CREATE TABLE settings (
  key        text PRIMARY KEY,
  value      jsonb NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid
);

-- Least privilege for the application role.
GRANT SELECT, INSERT, UPDATE, DELETE ON
  users, user_totp, webauthn_credentials, backup_codes, sessions,
  password_reset_tokens, jobs, notifications, settings
TO orbio_app;
GRANT SELECT, INSERT, DELETE ON login_events TO orbio_app;   -- DELETE for retention pruning
GRANT SELECT, INSERT ON audit_log TO orbio_app;              -- never UPDATE/DELETE/TRUNCATE
GRANT SELECT, INSERT, DELETE ON job_logs TO orbio_app;
GRANT USAGE ON SEQUENCE audit_log_id_seq, job_logs_id_seq TO orbio_app;
GRANT EXECUTE ON FUNCTION orbio_uuidv7() TO orbio_app;

-- +goose Down
DROP TABLE settings, notifications, job_logs, jobs, audit_log, password_reset_tokens,
  login_events, sessions, backup_codes, webauthn_credentials, user_totp, users;
DROP FUNCTION audit_log_reject_change();
DROP FUNCTION orbio_uuidv7();
