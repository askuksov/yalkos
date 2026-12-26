-- +goose Up
-- A milestone lead must see the milestone's project, as an issue assignee
-- must. Leads stored before the rule who cannot see their private project are
-- cleared once here, without history entries: a one-off data fix.
UPDATE milestones m SET lead_id = NULL
FROM projects p, users u
WHERE p.id = m.project_id AND u.id = m.lead_id
  AND NOT can_see_project(p.id, p.visibility, u.id, u.role IN ('owner', 'admin'));

-- +goose Down
SELECT 1;
