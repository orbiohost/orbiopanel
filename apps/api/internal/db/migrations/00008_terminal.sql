-- +goose Up
-- Phase 1b step 9: web terminal sessions (PLAN P1-D10). Who opened a shell
-- in which account, when, for how long and why it ended. Keystrokes and
-- output are never stored.

CREATE TABLE terminal_sessions (
  id          uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id  uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  started_at  timestamptz NOT NULL DEFAULT now(),
  ended_at    timestamptz,
  end_reason  text CHECK (end_reason IN (
    'closed', 'exited', 'idle', 'max_duration', 'session_ended', 'account_unavailable',
    'agent_error', 'server_stopped', 'lost')),
  ip          inet,
  CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);
CREATE INDEX terminal_sessions_account_idx ON terminal_sessions (account_id, started_at DESC);
CREATE INDEX terminal_sessions_open_idx ON terminal_sessions (user_id, account_id) WHERE ended_at IS NULL;

GRANT SELECT, INSERT, UPDATE ON terminal_sessions TO orbio_app;

-- +goose Down
DROP TABLE terminal_sessions;
