-- +goose Up
-- Phase 1b step 10: cron jobs (PLAN P1-D11). Jobs run inside the account's
-- container (supercronic); the agent writes the crontab from these rows.
-- Runs are read back from the runner's records in the account home: they
-- are customer data, shown as text, never trusted for anything else.

CREATE TABLE cron_jobs (
  id                uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id        uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  -- Normalised by the API: five numeric fields or an @macro. UTC.
  schedule          text NOT NULL CHECK (length(schedule) BETWEEN 1 AND 128),
  command           text NOT NULL CHECK (length(command) BETWEEN 1 AND 4096),
  enabled           boolean NOT NULL DEFAULT true,
  notify_on_failure boolean NOT NULL DEFAULT false,
  -- At most one failure notification per job per hour.
  last_notified_at  timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX cron_jobs_account_idx ON cron_jobs (account_id, created_at);

CREATE TABLE cron_runs (
  id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  cron_job_id      uuid NOT NULL REFERENCES cron_jobs (id) ON DELETE CASCADE,
  -- The runner's start time in Unix nanoseconds: the run's identity.
  started_ns       bigint NOT NULL,
  started_at       timestamptz NOT NULL,
  finished_at      timestamptz,
  exit_code        integer CHECK (exit_code BETWEEN 0 AND 255),
  output           text NOT NULL DEFAULT '' CHECK (length(output) <= 65536),
  output_truncated boolean NOT NULL DEFAULT false,
  CHECK ((finished_at IS NULL) = (exit_code IS NULL)),
  UNIQUE (cron_job_id, started_ns)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON cron_jobs, cron_runs TO orbio_app;
GRANT USAGE ON SEQUENCE cron_runs_id_seq TO orbio_app;

-- +goose Down
DROP TABLE cron_runs;
DROP TABLE cron_jobs;
