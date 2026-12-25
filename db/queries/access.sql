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
