-- name: CreateMilestone :one
INSERT INTO milestones (project_id, name, description, target_date, lead_id, sort_order, created_by, created_at, updated_at)
VALUES (@project_id, @name, @description, @target_date, @lead_id,
    (SELECT COALESCE(max(sort_order), 0) + 1000 FROM milestones WHERE project_id = @project_id),
    @created_by, @now, @now)
RETURNING *;

-- name: GetMilestone :one
-- No row when the viewer cannot see the milestone's project.
SELECT m.* FROM milestones m JOIN projects p ON p.id = m.project_id
WHERE m.id = @id AND can_see_project(p.id, p.visibility, @viewer::uuid, @sees_all::bool);

-- name: GetMilestoneForUpdate :one
SELECT * FROM milestones WHERE id = $1 FOR UPDATE;

-- name: ListMilestonesByIDs :many
-- Milestones of projects the viewer cannot see are left out.
SELECT * FROM milestones
WHERE id = ANY(@ids::uuid[])
  AND project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool));

-- name: ListProjectMilestones :many
-- None when the viewer cannot see the project.
SELECT m.* FROM milestones m JOIN projects p ON p.id = m.project_id
WHERE m.project_id = @project_id AND can_see_project(p.id, p.visibility, @viewer::uuid, @sees_all::bool)
ORDER BY m.sort_order, m.id;

-- name: ListMilestonesByProjects :many
-- Projects the viewer cannot see have none.
SELECT * FROM milestones
WHERE project_id = ANY(@project_ids::uuid[])
  AND project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
ORDER BY project_id, sort_order, id;

-- name: ListAllMilestones :many
-- Milestones of projects the viewer cannot see are left out.
SELECT m.* FROM milestones m JOIN projects p ON p.id = m.project_id
WHERE (@include_archived::boolean OR p.archived_at IS NULL)
  AND m.project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
ORDER BY m.created_at, m.id;

-- name: UpdateMilestone :one
UPDATE milestones SET
    name = @name, description = @description, target_date = @target_date, lead_id = @lead_id,
    status_manual = @status_manual, updated_at = @now
WHERE id = @id
RETURNING *;

-- name: SetMilestoneSortOrder :one
-- Sets the order and moves updated_at; returns the values before the write.
WITH old AS (
    SELECT m.id, m.sort_order, m.updated_at FROM milestones m WHERE m.id = @id FOR UPDATE
)
UPDATE milestones SET sort_order = @sort_order, updated_at = @now
FROM old
WHERE milestones.id = old.id
RETURNING old.sort_order AS old_sort_order, old.updated_at AS old_updated_at;

-- name: DeleteMilestone :exec
DELETE FROM milestones WHERE id = $1;

-- name: ClearIssuesMilestone :many
-- Live issues of the milestone lose it, each comes back with its previous
-- updated_at; deleted ones are cleared by the FK.
WITH old AS (
    SELECT i.id, i.updated_at FROM issues i WHERE i.milestone_id = @milestone_id AND i.deleted_at IS NULL FOR UPDATE
)
UPDATE issues SET milestone_id = NULL, updated_at = @now
FROM old
WHERE issues.id = old.id
RETURNING issues.id, old.updated_at AS old_updated_at;

-- name: MilestoneProgress :many
-- Per milestone over live issues: completed, non-canceled (total) and
-- started-or-completed (active). One row for every milestone of ids that
-- exists in a project the viewer can see, zeros when it has no issues.
SELECT m.id AS milestone_id,
    count(st.id) FILTER (WHERE st.type = 'completed')::int AS completed,
    count(st.id) FILTER (WHERE st.type <> 'canceled')::int AS total,
    count(st.id) FILTER (WHERE st.type IN ('started', 'completed'))::int AS active
FROM milestones m
LEFT JOIN issues i ON i.milestone_id = m.id AND i.deleted_at IS NULL
LEFT JOIN states st ON st.id = i.state_id
WHERE m.id = ANY(@ids::uuid[])
  AND m.project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
GROUP BY m.id;
