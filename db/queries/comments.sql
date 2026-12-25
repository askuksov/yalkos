-- name: CreateComment :one
INSERT INTO comments (issue_id, author_id, body, created_at, updated_at)
VALUES (@issue_id, @author_id, @body, @now, @now)
RETURNING *;

-- name: GetComment :one
SELECT * FROM comments WHERE id = $1;

-- name: GetCommentForUpdate :one
SELECT * FROM comments WHERE id = $1 FOR UPDATE;

-- name: UpdateComment :one
UPDATE comments SET body = @body, edited_at = @now::timestamptz, updated_at = @now::timestamptz WHERE id = @id RETURNING *;

-- name: DeleteComment :exec
DELETE FROM comments WHERE id = $1;

-- name: ListCommentsByIDs :many
-- Comments on issues of projects the viewer cannot see are left out.
SELECT c.* FROM comments c JOIN issues i ON i.id = c.issue_id
WHERE c.id = ANY(@ids::uuid[])
  AND i.project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool));

-- name: ListCommentsForward :many
-- None when the viewer cannot see the issue's project.
SELECT * FROM comments
WHERE issue_id = @issue_id
  AND EXISTS (SELECT 1 FROM issues i JOIN projects p ON p.id = i.project_id
              WHERE i.id = @issue_id AND can_see_project(p.id, p.visibility, @viewer::uuid, @sees_all::bool))
  AND (sqlc.narg(after_at)::timestamptz IS NULL OR (created_at, id) > (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY created_at, id
LIMIT @lim;

-- name: ListCommentsBackward :many
SELECT * FROM comments
WHERE issue_id = @issue_id
  AND EXISTS (SELECT 1 FROM issues i JOIN projects p ON p.id = i.project_id
              WHERE i.id = @issue_id AND can_see_project(p.id, p.visibility, @viewer::uuid, @sees_all::bool))
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT @lim;

-- name: CommentCounts :many
-- Issues of projects the viewer cannot see have no row.
SELECT c.issue_id, count(*)::int AS n FROM comments c JOIN issues i ON i.id = c.issue_id
WHERE c.issue_id = ANY(@issue_ids::uuid[])
  AND i.project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
GROUP BY c.issue_id;
