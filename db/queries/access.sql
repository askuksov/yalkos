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

-- name: ProjectAccess :many
-- Every project with its visibility: one row for a workspace project, one row
-- per member of a private project, and one row with a NULL user for a private
-- project without members. One statement, so that it is consistent.
SELECT p.id AS project_id, p.visibility, m.user_id
FROM projects p LEFT JOIN project_members m ON m.project_id = p.id AND p.visibility = 'private';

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

-- name: ClearHiddenLeads :many
-- Clears the lead of the milestones of the given projects when the lead
-- cannot see the milestone's project. Each row names the milestone, the lead
-- it had and its former updated_at.
WITH old AS (
    SELECT m.id, m.updated_at FROM milestones m
    JOIN projects p ON p.id = m.project_id
    JOIN users u ON u.id = m.lead_id
    WHERE m.project_id = ANY(@project_ids::uuid[])
      AND NOT can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'))
    FOR UPDATE OF m
)
UPDATE milestones m SET lead_id = NULL, updated_at = @now
FROM old, users u
WHERE m.id = old.id AND u.id = m.lead_id
RETURNING m.id AS milestone_id, m.project_id, u.id AS user_id, old.updated_at AS old_updated_at;

-- name: ListLedMilestoneProjects :many
-- The projects with a milestone led by user_id, each once.
SELECT DISTINCT project_id FROM milestones WHERE lead_id = @user_id ORDER BY project_id;

-- name: AccessImpact :one
-- What turning the project to @visibility and removing removed_user (NULL:
-- no one) from its members would take away: the active users who see it now
-- and would not after, its live issues whose assignee would not see it and
-- its milestones whose lead would not see it. The removed user is judged as a
-- viewer with no membership.
WITH users_after AS (
    SELECT u.id, u.disabled,
           can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin')) AS sees_now,
           can_see_project(p.id, @visibility::text,
               CASE WHEN u.id = sqlc.narg(removed_user)::uuid THEN NULL ELSE u.id END,
               u.role IN ('owner', 'admin')) AS sees_after
    FROM users u JOIN projects p ON p.id = @project_id
)
SELECT
    (SELECT count(*) FROM users_after a WHERE NOT a.disabled AND a.sees_now AND NOT a.sees_after)::int AS users_losing_access,
    (SELECT count(*) FROM issues i JOIN users_after a ON a.id = i.assignee_id
     WHERE i.project_id = @project_id AND i.deleted_at IS NULL AND NOT a.sees_after)::int AS issues_unassigned,
    (SELECT count(*) FROM milestones m JOIN users_after a ON a.id = m.lead_id
     WHERE m.project_id = @project_id AND NOT a.sees_after)::int AS milestones_lead_cleared;

-- name: MoveImpactUnassigned :many
-- The users who would be unassigned when the live issues issue_ids move into
-- project to_project: assignees who cannot see it, each once, by name.
SELECT DISTINCT u.id, u.name FROM issues i
JOIN users u ON u.id = i.assignee_id
JOIN projects t ON t.id = @to_project
WHERE i.id = ANY(@issue_ids::uuid[]) AND i.deleted_at IS NULL
  AND NOT can_see_project(t.id, t.visibility, u.id, u.role IN ('owner', 'admin'))
ORDER BY u.name, u.id;

-- name: MoveImpactFollowers :one
-- How many distinct active followers of the live issues issue_ids see the
-- issue they follow now and cannot see project to_project; the issues'
-- assignees are left out (they are counted as unassigned).
SELECT count(DISTINCT u.id)::int FROM issue_subscriptions s
JOIN users u ON u.id = s.user_id
JOIN issues i ON i.id = s.issue_id
JOIN projects src ON src.id = i.project_id
JOIN projects t ON t.id = @to_project
WHERE s.issue_id = ANY(@issue_ids::uuid[]) AND i.deleted_at IS NULL AND s.subscribed AND NOT u.disabled
  AND can_see_project(src.id, src.visibility, u.id, u.role IN ('owner', 'admin'))
  AND NOT can_see_project(t.id, t.visibility, u.id, u.role IN ('owner', 'admin'))
  AND u.id NOT IN (
      SELECT a.assignee_id FROM issues a
      WHERE a.id = ANY(@issue_ids::uuid[]) AND a.deleted_at IS NULL AND a.assignee_id IS NOT NULL
  );
