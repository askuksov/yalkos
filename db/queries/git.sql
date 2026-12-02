-- name: ListGitConnections :many
-- With the number of repositories.
SELECT c.id, c.provider, c.name, c.enabled, c.created_at, c.updated_at,
       (SELECT count(*) FROM git_repositories r WHERE r.connection_id = c.id)::integer AS repositories,
       c.last_event_at
FROM git_connections c
ORDER BY c.created_at DESC, c.id DESC;

-- name: GetGitConnection :one
SELECT c.id, c.provider, c.name, c.enabled, c.created_at, c.updated_at,
       (SELECT count(*) FROM git_repositories r WHERE r.connection_id = c.id)::integer AS repositories,
       c.last_event_at
FROM git_connections c
WHERE c.id = $1;

-- name: GetGitConnectionForUpdate :one
SELECT * FROM git_connections WHERE id = $1 FOR UPDATE;

-- name: CountGitConnections :one
SELECT count(*) FROM git_connections;

-- name: LockWorkspaceForGit :exec
-- Serializes creations so the per-workspace limit holds under concurrency.
SELECT id FROM workspaces LIMIT 1 FOR NO KEY UPDATE;

-- name: CreateGitConnection :one
INSERT INTO git_connections (workspace_id, provider, name, secret, created_by, created_at, updated_at)
VALUES ((SELECT id FROM workspaces LIMIT 1), @provider, @name, @secret, @created_by, @now, @now)
RETURNING id;

-- name: UpdateGitConnection :exec
UPDATE git_connections SET name = @name, enabled = @enabled, secret = @secret, updated_at = @now
WHERE id = @id;

-- name: DeleteGitConnection :exec
DELETE FROM git_connections WHERE id = $1;
