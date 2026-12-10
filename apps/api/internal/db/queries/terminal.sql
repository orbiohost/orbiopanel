-- name: StartTerminalSession :one
INSERT INTO terminal_sessions (account_id, user_id, ip)
VALUES (@account_id, @user_id, sqlc.narg(ip))
RETURNING *;

-- name: EndTerminalSession :exec
UPDATE terminal_sessions SET ended_at = now(), end_reason = @end_reason
WHERE id = @id AND ended_at IS NULL;

-- EndLostTerminalSessions closes rows a crashed API left open. Called while
-- holding the user's terminal lock for the account, so none of them is live.
-- name: EndLostTerminalSessions :exec
UPDATE terminal_sessions SET ended_at = now(), end_reason = 'lost'
WHERE user_id = @user_id AND account_id = @account_id AND ended_at IS NULL;
