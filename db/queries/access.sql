-- name: CanSeeProject :one
-- No row when the project does not exist.
SELECT can_see_project(id, visibility, @viewer::uuid, @sees_all::bool)::bool AS visible
FROM projects WHERE id = @id;

-- name: VisibleProjectIDs :many
SELECT id FROM projects
WHERE id = ANY(@ids::uuid[])
  AND id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool));

-- name: UsersWhoCanSeeProject :many
SELECT u.id FROM users u JOIN projects p ON p.id = @project_id
WHERE u.id = ANY(@user_ids::uuid[])
  AND can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'));

-- name: PrivateProjectMembers :many
-- One row per member of each private project; a private project with no
-- members has one row with a NULL user.
SELECT p.id AS project_id, m.user_id
FROM projects p LEFT JOIN project_members m ON m.project_id = p.id
WHERE p.visibility = 'private';

-- name: AdminUserIDs :many
SELECT id FROM users WHERE role IN ('owner', 'admin');

-- name: UnassignHidden :many
-- Clears the assignee of live issues of the given projects (only issue_ids,
-- unless all_issues) when the assignee cannot see the issue's project. Each
-- row names the issue, the assignee it had and its former updated_at.
WITH old AS (
    SELECT i.id, i.updated_at FROM issues i
    JOIN projects p ON p.id = i.project_id
    JOIN users u ON u.id = i.assignee_id
    WHERE i.project_id = ANY(@project_ids::uuid[])
      AND (@all_issues::bool OR i.id = ANY(@issue_ids::uuid[]))
      AND i.deleted_at IS NULL
      AND NOT can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))
    FOR UPDATE OF i
)
UPDATE issues i SET assignee_id = NULL, updated_at = @now
FROM old, users u
WHERE i.id = old.id AND u.id = i.assignee_id
RETURNING i.id AS issue_id, i.project_id, u.id AS user_id, old.updated_at AS old_updated_at;
