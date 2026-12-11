-- name: GetMetricCounters :many
SELECT * FROM metric_counters WHERE key = ANY(@keys::text[]);

-- name: PutMetricCounters :exec
INSERT INTO metric_counters (key, read_at, cpu_seconds, rx_bytes, tx_bytes, read_bytes, write_bytes, requests)
VALUES (@key, @read_at, @cpu_seconds, @rx_bytes, @tx_bytes, @read_bytes, @write_bytes, @requests)
ON CONFLICT (key) DO UPDATE SET read_at = EXCLUDED.read_at, cpu_seconds = EXCLUDED.cpu_seconds,
  rx_bytes = EXCLUDED.rx_bytes, tx_bytes = EXCLUDED.tx_bytes, read_bytes = EXCLUDED.read_bytes,
  write_bytes = EXCLUDED.write_bytes, requests = EXCLUDED.requests;

-- InsertMetricPoint stores one raw (one-minute) point. A second point for
-- the same minute only fills columns the first left empty (an app's usage
-- and its requests arrive separately).
-- name: InsertMetricPoint :exec
INSERT INTO metric_points (scope, scope_id, res, ts, cpu_pct, mem_bytes, mem_total_bytes, load1,
  net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps, disk_used_bytes, disk_total_bytes, requests, bytes_out)
VALUES (@scope, @scope_id, 60, date_trunc('minute', @ts::timestamptz), @cpu_pct, @mem_bytes, @mem_total_bytes, @load1,
  @net_rx_bps, @net_tx_bps, @disk_read_bps, @disk_write_bps, @disk_used_bytes, @disk_total_bytes, @requests, @bytes_out)
ON CONFLICT (scope, scope_id, res, ts) DO UPDATE SET
  cpu_pct = COALESCE(metric_points.cpu_pct, EXCLUDED.cpu_pct),
  mem_bytes = COALESCE(metric_points.mem_bytes, EXCLUDED.mem_bytes),
  mem_total_bytes = COALESCE(metric_points.mem_total_bytes, EXCLUDED.mem_total_bytes),
  load1 = COALESCE(metric_points.load1, EXCLUDED.load1),
  net_rx_bps = COALESCE(metric_points.net_rx_bps, EXCLUDED.net_rx_bps),
  net_tx_bps = COALESCE(metric_points.net_tx_bps, EXCLUDED.net_tx_bps),
  disk_read_bps = COALESCE(metric_points.disk_read_bps, EXCLUDED.disk_read_bps),
  disk_write_bps = COALESCE(metric_points.disk_write_bps, EXCLUDED.disk_write_bps),
  disk_used_bytes = COALESCE(metric_points.disk_used_bytes, EXCLUDED.disk_used_bytes),
  disk_total_bytes = COALESCE(metric_points.disk_total_bytes, EXCLUDED.disk_total_bytes),
  requests = COALESCE(metric_points.requests, EXCLUDED.requests),
  bytes_out = COALESCE(metric_points.bytes_out, EXCLUDED.bytes_out);

-- RollupMetrics5m recomputes the 5-minute points from the raw points since
-- @since (the start of a bucket). Idempotent.
-- name: RollupMetrics5m :exec
INSERT INTO metric_points (scope, scope_id, res, ts, samples, cpu_pct, mem_bytes, mem_total_bytes, load1,
  net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps, disk_used_bytes, disk_total_bytes, requests, bytes_out)
SELECT p.scope, p.scope_id, 300, date_bin('5 minutes', p.ts, TIMESTAMPTZ '2000-01-01'), count(*)::int,
  avg(p.cpu_pct), avg(p.mem_bytes)::bigint, max(p.mem_total_bytes), avg(p.load1),
  avg(p.net_rx_bps), avg(p.net_tx_bps), avg(p.disk_read_bps), avg(p.disk_write_bps),
  max(p.disk_used_bytes), max(p.disk_total_bytes), sum(p.requests)::bigint, sum(p.bytes_out)::bigint
FROM metric_points p WHERE p.res = 60 AND p.ts >= @since::timestamptz
GROUP BY 1, 2, 4
ON CONFLICT (scope, scope_id, res, ts) DO UPDATE SET samples = EXCLUDED.samples, cpu_pct = EXCLUDED.cpu_pct,
  mem_bytes = EXCLUDED.mem_bytes, mem_total_bytes = EXCLUDED.mem_total_bytes, load1 = EXCLUDED.load1,
  net_rx_bps = EXCLUDED.net_rx_bps, net_tx_bps = EXCLUDED.net_tx_bps, disk_read_bps = EXCLUDED.disk_read_bps,
  disk_write_bps = EXCLUDED.disk_write_bps, disk_used_bytes = EXCLUDED.disk_used_bytes,
  disk_total_bytes = EXCLUDED.disk_total_bytes, requests = EXCLUDED.requests, bytes_out = EXCLUDED.bytes_out;

-- RollupMetrics1h does the same for hourly points.
-- name: RollupMetrics1h :exec
INSERT INTO metric_points (scope, scope_id, res, ts, samples, cpu_pct, mem_bytes, mem_total_bytes, load1,
  net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps, disk_used_bytes, disk_total_bytes, requests, bytes_out)
SELECT p.scope, p.scope_id, 3600, date_trunc('hour', p.ts), count(*)::int,
  avg(p.cpu_pct), avg(p.mem_bytes)::bigint, max(p.mem_total_bytes), avg(p.load1),
  avg(p.net_rx_bps), avg(p.net_tx_bps), avg(p.disk_read_bps), avg(p.disk_write_bps),
  max(p.disk_used_bytes), max(p.disk_total_bytes), sum(p.requests)::bigint, sum(p.bytes_out)::bigint
FROM metric_points p WHERE p.res = 60 AND p.ts >= @since::timestamptz
GROUP BY 1, 2, 4
ON CONFLICT (scope, scope_id, res, ts) DO UPDATE SET samples = EXCLUDED.samples, cpu_pct = EXCLUDED.cpu_pct,
  mem_bytes = EXCLUDED.mem_bytes, mem_total_bytes = EXCLUDED.mem_total_bytes, load1 = EXCLUDED.load1,
  net_rx_bps = EXCLUDED.net_rx_bps, net_tx_bps = EXCLUDED.net_tx_bps, disk_read_bps = EXCLUDED.disk_read_bps,
  disk_write_bps = EXCLUDED.disk_write_bps, disk_used_bytes = EXCLUDED.disk_used_bytes,
  disk_total_bytes = EXCLUDED.disk_total_bytes, requests = EXCLUDED.requests, bytes_out = EXCLUDED.bytes_out;

-- name: ListMetricPoints :many
SELECT ts, cpu_pct, mem_bytes, mem_total_bytes, load1, net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps,
  disk_used_bytes, disk_total_bytes, requests, bytes_out
FROM metric_points
WHERE scope = @scope AND scope_id = @scope_id AND res = @res AND ts >= @since::timestamptz
ORDER BY ts;

-- PruneMetrics applies retention and drops points and counters of deleted
-- accounts and sites.
-- name: PruneMetrics :execrows
DELETE FROM metric_points p
WHERE (p.res = 60 AND p.ts < now() - interval '7 days')
   OR (p.res = 300 AND p.ts < now() - interval '30 days')
   OR (p.res = 3600 AND p.ts < now() - interval '13 months')
   OR (p.scope = 'account' AND NOT EXISTS (SELECT 1 FROM hosting_accounts a WHERE a.id = p.scope_id))
   OR (p.scope = 'site' AND NOT EXISTS (SELECT 1 FROM sites s WHERE s.id = p.scope_id))
   OR (p.scope = 'app' AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id = p.scope_id));

-- name: PruneMetricCounters :exec
DELETE FROM metric_counters WHERE read_at < now() - interval '1 day';

-- name: StatsAccounts :many
SELECT id, name, linux_uid, owner_id, limits, status FROM hosting_accounts WHERE status <> 'deleting';

-- name: StatsDomains :many
-- Every domain with its site or app.
SELECT d.name, d.site_id, d.app_id FROM domains d;

-- name: StatsApps :many
SELECT a.id, h.name AS account FROM apps a JOIN hosting_accounts h ON h.id = a.account_id;

-- name: GetAccountDiskUsage :one
SELECT * FROM account_disk_usage WHERE account_id = @account_id;

-- name: PutAccountDiskUsage :exec
INSERT INTO account_disk_usage (account_id, used_bytes, complete, measured_at)
VALUES (@account_id, @used_bytes, @complete, now())
ON CONFLICT (account_id) DO UPDATE SET used_bytes = EXCLUDED.used_bytes, complete = EXCLUDED.complete,
  measured_at = EXCLUDED.measured_at;

-- ClaimDiskNotice allows one disk warning per account per day; no row
-- means one was sent recently.
-- name: ClaimDiskNotice :many
UPDATE account_disk_usage SET notified_at = now()
WHERE account_id = @account_id AND (notified_at IS NULL OR notified_at < now() - interval '1 day')
RETURNING account_id;
