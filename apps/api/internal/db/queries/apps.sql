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
UPDATE apps SET runtime_version = @runtime_version, preset = @preset, git_url = @git_url,
  git_branch = @git_branch, build_cmd = @build_cmd, release_cmd = @release_cmd,
  start_cmd = @start_cmd, health_path = @health_path, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteApp :exec
DELETE FROM apps WHERE id = @id;
