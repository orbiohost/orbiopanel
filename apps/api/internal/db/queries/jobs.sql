-- name: CreateJob :one
INSERT INTO jobs (owner_id, kind) VALUES ($1, $2) RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id = $1;

-- name: StartJob :exec
UPDATE jobs SET status = 'running', started_at = now() WHERE id = $1 AND status = 'queued';

-- name: SetJobProgress :exec
UPDATE jobs SET progress = $2 WHERE id = $1;

-- name: FinishJob :exec
UPDATE jobs SET status = $2, error = $3, progress = CASE WHEN $2 = 'succeeded' THEN 100 ELSE progress END, finished_at = now()
WHERE id = $1;

-- name: InsertJobLog :one
INSERT INTO job_logs (job_id, level, line) VALUES ($1, $2, $3) RETURNING id, at;

-- name: ListJobLogs :many
SELECT id, at, level, line FROM job_logs
WHERE job_id = sqlc.arg(job_id) AND id > sqlc.arg(after_id)
ORDER BY id
LIMIT sqlc.arg(lim);

-- name: CreateNotification :exec
INSERT INTO notifications (user_id, kind, title, body, link) VALUES ($1, $2, $3, $4, $5);

-- name: ListNotifications :many
SELECT * FROM notifications WHERE user_id = $1 ORDER BY id DESC LIMIT $2;

-- name: CountUnreadNotifications :one
SELECT count(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL;

-- name: MarkNotificationsRead :exec
UPDATE notifications SET read_at = now() WHERE user_id = $1 AND id = ANY(sqlc.arg(ids)::uuid[]) AND read_at IS NULL;

-- name: MarkAllNotificationsRead :exec
UPDATE notifications SET read_at = now() WHERE user_id = $1 AND read_at IS NULL;
