-- +goose Up
-- Phase 1b step 11: stats (PLAN P1-D13). The worker reads counters from the
-- agent every minute, turns them into rates and stores one raw point per
-- minute, rolled up into 5-minute and hourly points. Retention is by
-- DELETE (raw 7 days, 5-minute 30 days, hourly 13 months), not partitions:
-- the app role cannot create or drop tables (P1-C61).

-- The last counters read, to turn the next read into rates. key is "host",
-- "account:<uuid>" or "edge:<host name>".
CREATE TABLE metric_counters (
  key         text PRIMARY KEY CHECK (length(key) BETWEEN 1 AND 300),
  read_at     timestamptz NOT NULL,
  cpu_seconds double precision NOT NULL DEFAULT 0,
  rx_bytes    bigint NOT NULL DEFAULT 0,
  tx_bytes    bigint NOT NULL DEFAULT 0,
  read_bytes  bigint NOT NULL DEFAULT 0,
  write_bytes bigint NOT NULL DEFAULT 0,
  requests    bigint NOT NULL DEFAULT 0
);

-- One point per scope, resolution and bucket. scope_id is the account or
-- site id (no foreign key: points outlive a deleted account until the
-- hourly prune); the host uses the nil uuid. Columns a scope does not
-- measure stay NULL.
CREATE TABLE metric_points (
  scope            text NOT NULL CHECK (scope IN ('host', 'account', 'site')),
  scope_id         uuid NOT NULL,
  res              integer NOT NULL CHECK (res IN (60, 300, 3600)),
  ts               timestamptz NOT NULL,
  samples          integer NOT NULL DEFAULT 1,
  -- host: percent of all CPUs; account: percent of one CPU.
  cpu_pct          double precision,
  mem_bytes        bigint,
  -- host: physical memory; account: the container's limit.
  mem_total_bytes  bigint,
  load1            double precision,
  net_rx_bps       double precision,
  net_tx_bps       double precision,
  disk_read_bps    double precision,
  disk_write_bps   double precision,
  disk_used_bytes  bigint,
  disk_total_bytes bigint,
  -- site: requests and response bytes in the bucket.
  requests         bigint,
  bytes_out        bigint,
  PRIMARY KEY (scope, scope_id, res, ts)
);
CREATE INDEX metric_points_prune_idx ON metric_points (res, ts);

-- Hourly disk usage of each account's home.
CREATE TABLE account_disk_usage (
  account_id  uuid PRIMARY KEY REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  used_bytes  bigint NOT NULL,
  complete    boolean NOT NULL,
  measured_at timestamptz NOT NULL,
  -- The 90% warning is sent at most once a day.
  notified_at timestamptz
);

GRANT SELECT, INSERT, UPDATE, DELETE ON metric_counters, metric_points, account_disk_usage TO orbio_app;

-- +goose Down
DROP TABLE account_disk_usage;
DROP TABLE metric_points;
DROP TABLE metric_counters;
