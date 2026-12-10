-- name: ListApps :many
SELECT * FROM apps WHERE account_id = @account_id ORDER BY name;

-- name: GetApp :one
SELECT * FROM apps WHERE id = @id;

-- name: CountApps :one
SELECT count(*) FROM apps WHERE account_id = @account_id;

-- name: CreateApp :one
INSERT INTO apps (account_id, name, runtime, runtime_version, preset, git_url, git_branch,
  build_cmd, release_cmd, start_cmd, health_path)
VALUES (@account_id, @name, @runtime, @runtime_version, @preset, @git_url, @git_branch,
  @build_cmd, @release_cmd, @start_cmd, @health_path)
RETURNING *;

-- name: UpdateApp :one
-- A new repository URL forgets the pinned host key of the old server.
UPDATE apps SET git_host_key = CASE WHEN git_url = @git_url THEN git_host_key END,
  runtime_version = @runtime_version, preset = @preset, git_url = @git_url,
  git_branch = @git_branch, build_cmd = @build_cmd, release_cmd = @release_cmd,
  start_cmd = @start_cmd, health_path = @health_path, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteApp :exec
DELETE FROM apps WHERE id = @id;

-- name: StartAppDeploy :one
-- One deploy per app at a time; a deploy that has not finished within an
-- hour (its worker died) no longer blocks the next.
UPDATE apps SET status = 'deploying', updated_at = now()
WHERE id = @id AND (status <> 'deploying' OR updated_at < now() - interval '1 hour')
RETURNING *;

-- name: SetAppStatus :exec
UPDATE apps SET status = @status, updated_at = now() WHERE id = @id;

-- name: CreateAppRelease :one
-- Numbers count up per app; the app's deploying status keeps two deploys
-- from racing for one.
INSERT INTO app_releases (app_id, number, job_id)
SELECT @app_id, COALESCE(max(number), 0) + 1, @job_id FROM app_releases WHERE app_id = @app_id
RETURNING *;

-- name: GetAppRelease :one
SELECT * FROM app_releases WHERE id = @id;

-- name: ListAppReleases :many
SELECT * FROM app_releases WHERE app_id = @app_id ORDER BY number DESC LIMIT 50;

-- name: SetReleaseBuilt :exec
UPDATE app_releases SET status = 'ready', commit_sha = @commit_sha, commit_message = @commit_message
WHERE id = @id;

-- name: FailRelease :exec
UPDATE app_releases SET status = 'failed', error = @error, finished_at = now() WHERE id = @id;

-- name: RetireLiveReleases :exec
UPDATE app_releases SET status = 'retired' WHERE app_id = @app_id AND status = 'live';

-- name: MakeReleaseLive :exec
UPDATE app_releases SET status = 'live', port = @port, started_at = now(), finished_at = now() WHERE id = @id;

-- name: SetAppLive :exec
UPDATE apps SET status = 'running', current_release_id = @release_id, updated_at = now() WHERE id = @id;

-- name: LiveReleasePort :one
-- The port of the app's live release (0 if none).
SELECT COALESCE((SELECT r.port FROM apps p JOIN app_releases r ON r.id = p.current_release_id
  WHERE p.id = @app_id AND r.status = 'live'), 0)::integer AS port;

-- name: ListAppDomains :many
SELECT * FROM domains WHERE app_id = @app_id ORDER BY name;

-- name: CountAppDomains :one
SELECT count(*)::int FROM domains WHERE app_id = @app_id;

-- name: CreateAppDomain :one
INSERT INTO domains (app_id, name) VALUES (@app_id, @name) RETURNING *;

-- name: ListUncheckedAppDomains :many
SELECT * FROM domains WHERE app_id = @app_id AND dns_checked_at IS NULL ORDER BY name LIMIT 100;

-- name: GetAppReleaseFor :one
SELECT * FROM app_releases WHERE id = @id AND app_id = @app_id;

-- name: KeptReleaseIDs :many
-- The releases whose folders stay: the live one and the newest built ones,
-- five in all (P2-D4).
SELECT id FROM app_releases
WHERE app_id = @app_id AND status IN ('live', 'retired', 'ready')
ORDER BY (status = 'live') DESC, number DESC
LIMIT 5;

-- name: MarkReleasesPruned :exec
UPDATE app_releases SET status = 'pruned'
WHERE app_id = @app_id AND status IN ('retired', 'ready') AND NOT (id = ANY(@keep::uuid[]));

-- name: ListAppEnv :many
SELECT name, updated_at FROM app_env WHERE app_id = @app_id ORDER BY name;

-- name: ListAppEnvSealed :many
SELECT name, value_sealed FROM app_env WHERE app_id = @app_id ORDER BY name;

-- name: UpsertAppEnv :exec
INSERT INTO app_env (app_id, name, value_sealed) VALUES (@app_id, @name, @value_sealed)
ON CONFLICT (app_id, name) DO UPDATE SET value_sealed = EXCLUDED.value_sealed, updated_at = now();

-- name: DeleteAppEnvExcept :many
DELETE FROM app_env WHERE app_id = @app_id AND NOT (name = ANY(@keep::text[])) RETURNING name;

-- name: SetAppDeployKey :one
UPDATE apps SET deploy_key_sealed = @sealed, deploy_key_public = @public_key, deploy_key_created_at = now(), updated_at = now()
WHERE id = @id RETURNING *;

-- name: ClearAppDeployKey :one
UPDATE apps SET deploy_key_sealed = NULL, deploy_key_public = NULL, deploy_key_created_at = NULL, updated_at = now()
WHERE id = @id RETURNING *;

-- name: PinAppGitHostKey :exec
-- Only the first key is pinned; a later one never replaces it here.
UPDATE apps SET git_host_key = @host_key WHERE id = @id AND git_host_key IS NULL AND git_url = @git_url;

-- name: ClearAppGitHostKey :one
UPDATE apps SET git_host_key = NULL, updated_at = now() WHERE id = @id RETURNING *;

-- name: SetAppWebhook :one
UPDATE apps SET webhook_secret_sealed = @sealed, webhook_created_at = now(), updated_at = now()
WHERE id = @id RETURNING *;

-- name: ClearAppWebhook :one
UPDATE apps SET webhook_secret_sealed = NULL, webhook_created_at = NULL, updated_at = now()
WHERE id = @id RETURNING *;
