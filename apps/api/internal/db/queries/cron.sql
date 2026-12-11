-- name: ListCronJobs :many
SELECT * FROM cron_jobs WHERE account_id = @account_id ORDER BY created_at, id;

-- name: GetCronJob :one
SELECT * FROM cron_jobs WHERE id = @id;

-- name: CountCronJobs :one
SELECT count(*) FROM cron_jobs WHERE account_id = @account_id;

-- name: CreateCronJob :one
INSERT INTO cron_jobs (account_id, schedule, command, enabled, notify_on_failure)
VALUES (@account_id, @schedule, @command, @enabled, @notify_on_failure)
RETURNING *;

-- name: UpdateCronJob :one
UPDATE cron_jobs
SET schedule = @schedule, command = @command, enabled = @enabled,
    notify_on_failure = @notify_on_failure, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteCronJob :exec
DELETE FROM cron_jobs WHERE id = @id;

-- LastCronRuns is each job's newest run, for the job list.
-- name: LastCronRuns :many
SELECT DISTINCT ON (r.cron_job_id) r.*
FROM cron_runs r JOIN cron_jobs j ON j.id = r.cron_job_id
WHERE j.account_id = @account_id
ORDER BY r.cron_job_id, r.started_ns DESC;

-- name: ListCronRuns :many
SELECT * FROM cron_runs WHERE cron_job_id = @cron_job_id ORDER BY started_ns DESC LIMIT 20;

-- CronRunsSince is where the next read of a job's runs starts: the oldest
-- run still waiting for its result (if it started in the last two hours;
-- older ones were cut off by a container stop), else just after the newest.
-- name: CronRunsSince :one
SELECT COALESCE(
  (SELECT min(started_ns) FROM cron_runs
    WHERE cron_runs.cron_job_id = @job_id AND finished_at IS NULL AND started_at > now() - interval '2 hours'),
  (SELECT max(started_ns) + 1 FROM cron_runs WHERE cron_runs.cron_job_id = @job_id),
  0)::bigint;

-- UpsertCronRun records a run, or its result once it has one. It returns
-- the row only when something changed, so each finished run is seen once.
-- name: UpsertCronRun :many
INSERT INTO cron_runs (cron_job_id, started_ns, started_at, finished_at, exit_code, output, output_truncated)
VALUES (@cron_job_id, @started_ns, @started_at, sqlc.narg(finished_at), sqlc.narg(exit_code), @output, @output_truncated)
ON CONFLICT ON CONSTRAINT cron_runs_cron_job_id_started_ns_key DO UPDATE
SET finished_at = EXCLUDED.finished_at, exit_code = EXCLUDED.exit_code,
    output = EXCLUDED.output, output_truncated = EXCLUDED.output_truncated
WHERE cron_runs.finished_at IS NULL
  AND (EXCLUDED.finished_at IS NOT NULL OR EXCLUDED.output <> cron_runs.output)
RETURNING *;

-- name: PruneCronRuns :exec
DELETE FROM cron_runs
WHERE cron_runs.cron_job_id = @job_id
  AND cron_runs.id NOT IN (SELECT k.id FROM cron_runs k WHERE k.cron_job_id = @job_id ORDER BY k.started_ns DESC LIMIT 20);

-- CronCollectTargets are the jobs whose runs the background check reads:
-- those of active accounts that are enabled or changed in the last two
-- hours (a run started before a job was turned off can still finish).
-- name: CronCollectTargets :many
SELECT j.id, j.account_id, j.command, j.notify_on_failure, a.name AS account_name, a.linux_uid, a.owner_id
FROM cron_jobs j JOIN hosting_accounts a ON a.id = j.account_id
WHERE a.status = 'active' AND a.desired_status = 'active'
  AND (j.enabled OR j.updated_at > now() - interval '2 hours')
ORDER BY a.id, j.id;

-- ClaimCronNotice allows one failure notice per job per hour; no row means
-- one was sent recently.
-- name: ClaimCronNotice :many
UPDATE cron_jobs SET last_notified_at = now()
WHERE id = @id AND (last_notified_at IS NULL OR last_notified_at < now() - interval '1 hour')
RETURNING id;
