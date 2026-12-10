-- +goose Up
-- Phase 3 step 3: backups (PLAN P3-D8 to P3-D12). One restic repository per
-- hosting account, encrypted with a random password sealed by the keyring.

CREATE TABLE account_backups (
  account_id       uuid PRIMARY KEY REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  password_sealed  bytea NOT NULL,
  enabled          boolean NOT NULL DEFAULT true,
  keep_daily       integer NOT NULL DEFAULT 7 CHECK (keep_daily BETWEEN 1 AND 365),
  keep_weekly      integer NOT NULL DEFAULT 4 CHECK (keep_weekly BETWEEN 0 AND 104),
  keep_monthly     integer NOT NULL DEFAULT 6 CHECK (keep_monthly BETWEEN 0 AND 120),
  -- Minute of the day (UTC) the daily backup starts; spread over the night.
  run_minute       integer NOT NULL CHECK (run_minute BETWEEN 0 AND 1439),
  last_started_at  timestamptz,
  last_finished_at timestamptz,
  last_status      text CHECK (last_status IN ('succeeded', 'failed')),
  last_error       text CHECK (length(last_error) <= 500),
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE backup_snapshots (
  id          uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id  uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  snapshot_id text NOT NULL CHECK (snapshot_id ~ '^[0-9a-f]{8,64}$'),
  files       bigint NOT NULL DEFAULT 0 CHECK (files >= 0),
  total_bytes bigint NOT NULL DEFAULT 0 CHECK (total_bytes >= 0),
  added_bytes bigint NOT NULL DEFAULT 0 CHECK (added_bytes >= 0),
  -- Databases dumped into the snapshot (.orbio-backup/databases/<name>.sql.gz).
  databases   text[] NOT NULL DEFAULT '{}',
  trigger     text NOT NULL CHECK (trigger IN ('manual', 'schedule')),
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (account_id, snapshot_id)
);
CREATE INDEX backup_snapshots_account_idx ON backup_snapshots (account_id, created_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON account_backups, backup_snapshots TO orbio_app;

-- +goose Down
DROP TABLE backup_snapshots;
DROP TABLE account_backups;
