-- name: CreateProject :one
INSERT INTO projects (workspace_id, key, name, description, icon, color, visibility, created_by, created_at, updated_at)
VALUES ((SELECT id FROM workspaces LIMIT 1), @key, @name, @description, @icon, @color, @visibility, @created_by, @now, @now)
RETURNING *;

-- name: GetProject :one
-- No row when the project does not exist or the viewer cannot see it.
SELECT * FROM projects
WHERE id = @id AND can_see_project(id, visibility, @viewer::uuid, @sees_all::bool);

-- name: GetProjectForUpdate :one
SELECT * FROM projects WHERE id = $1 FOR UPDATE;

-- name: LockProjectsForUpdate :many
-- Locks in id order, the order every writer that holds several projects uses.
SELECT id FROM projects WHERE id = ANY(@ids::uuid[]) ORDER BY id FOR UPDATE;

-- name: LockAllProjects :many
-- Every project, locked in id order (the order of LockProjectsForUpdate).
SELECT id FROM projects ORDER BY id FOR UPDATE;

-- name: ListAssignedIssues :many
-- The live issues assigned to user_id, with their projects.
SELECT id, project_id FROM issues WHERE assignee_id = @user_id::uuid AND deleted_at IS NULL ORDER BY id;

-- name: ListProjectLiveIssueIDs :many
SELECT id FROM issues WHERE project_id = $1 AND deleted_at IS NULL ORDER BY id;

-- name: GetProjectByKey :one
-- Current or former key; no row when the viewer cannot see the project.
SELECT p.* FROM projects p JOIN project_keys k ON k.project_id = p.id
WHERE k.key = @key AND can_see_project(p.id, p.visibility, @viewer::uuid, @sees_all::bool);

-- name: ListProjectsForward :many
SELECT sqlc.embed(projects), lower(name)::text AS sort_name FROM projects
WHERE (@include_archived::bool OR archived_at IS NULL)
  AND id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
  AND (sqlc.narg(after_name)::text IS NULL OR (lower(name), id) > (sqlc.narg(after_name)::text, sqlc.narg(after_id)::uuid))
ORDER BY lower(name), id
LIMIT @lim;

-- name: ListProjectsBackward :many
SELECT sqlc.embed(projects), lower(name)::text AS sort_name FROM projects
WHERE (@include_archived::bool OR archived_at IS NULL)
  AND id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
  AND (sqlc.narg(before_name)::text IS NULL OR (lower(name), id) < (sqlc.narg(before_name)::text, sqlc.narg(before_id)::uuid))
ORDER BY lower(name) DESC, id DESC
LIMIT @lim;

-- name: ListProjectsByIDs :many
-- Projects the viewer cannot see are left out.
SELECT * FROM projects
WHERE id = ANY(@ids::uuid[])
  AND id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool));

-- name: UpdateProject :one
UPDATE projects
SET key = @key, name = @name, description = @description, icon = @icon, color = @color,
    visibility = @visibility, updated_at = @now
WHERE id = @id
RETURNING *;

-- name: SetProjectArchived :one
UPDATE projects SET archived_at = @archived_at, updated_at = @now WHERE id = @id RETURNING *;

-- name: DeleteProject :exec
DELETE FROM projects WHERE id = $1;

-- name: InsertProjectKey :exec
INSERT INTO project_keys (key, project_id) VALUES (@key, @project_id) ON CONFLICT (key) DO NOTHING;

-- name: GetProjectKeyOwner :one
SELECT project_id FROM project_keys WHERE key = $1;

-- name: NextIssueNumber :one
UPDATE projects SET sequence_counter = sequence_counter + 1 WHERE id = $1 RETURNING sequence_counter;
