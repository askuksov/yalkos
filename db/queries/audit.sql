-- name: InsertAuditEvents :exec
-- Inserts one row per array position, in position order. project_ids,
-- actor_ids and names carry the empty string for NULL (the Go array of uuid cannot hold NULL).
INSERT INTO audit_events (entity_type, entity_id, project_id, actor_id, action, changes, names, created_at)
SELECT (@entity_types::text[])[i], (@entity_ids::uuid[])[i], nullif((@project_ids::text[])[i], '')::uuid,
       nullif((@actor_ids::text[])[i], '')::uuid, (@actions::text[])[i], (@changes::text[])[i]::jsonb,
       nullif((@names::text[])[i], '')::jsonb, (@created_ats::timestamptz[])[i]
FROM generate_series(1, cardinality(@entity_types::text[])) AS i
ORDER BY i;

-- name: AuditNames :many
-- Names of the labels, milestones, states and projects (by key) an event
-- refers to, in one statement, with what each names (kind) and the project it
-- belongs to (a project's own id; none for a label). Plain reads (no row
-- locks): is_type is whether a label's group is the workspace's type group.
SELECT l.id, l.name, coalesce(l.parent_id = w.type_group_id, false)::boolean AS is_type,
       'label'::text AS kind, NULL::uuid AS project_id
FROM labels l JOIN workspaces w ON w.id = l.workspace_id
WHERE l.id = ANY(@label_ids::uuid[])
UNION ALL
SELECT id, name, false, 'milestone', project_id FROM milestones WHERE id = ANY(@milestone_ids::uuid[])
UNION ALL
SELECT id, name, false, 'state', project_id FROM states WHERE id = ANY(@state_ids::uuid[])
UNION ALL
SELECT id, key, false, 'project', id FROM projects WHERE id = ANY(@project_ids::uuid[]);

-- name: AuditVisibleNames :many
-- The ids history may name for the viewer: of project_ids, the projects it
-- can see; of unknown_ids (names stored without their project, and ids in
-- changes with no stored name), the live labels and the live milestones,
-- states, projects and issues (deleted ones too) of projects it can see.
-- Anything else (a removed or hidden row) is left out.
WITH visible AS (
    SELECT v.id FROM visible_project_ids(@viewer::uuid, @sees_all::bool) AS v (id)
)
SELECT p.id::uuid AS id FROM unnest(@project_ids::uuid[]) AS p (id) WHERE p.id IN (SELECT id FROM visible)
UNION
SELECT l.id FROM labels l WHERE l.id = ANY(@unknown_ids::uuid[])
UNION
SELECT m.id FROM milestones m WHERE m.id = ANY(@unknown_ids::uuid[]) AND m.project_id IN (SELECT id FROM visible)
UNION
SELECT st.id FROM states st WHERE st.id = ANY(@unknown_ids::uuid[]) AND st.project_id IN (SELECT id FROM visible)
UNION
SELECT pr.id FROM projects pr WHERE pr.id = ANY(@unknown_ids::uuid[]) AND pr.id IN (SELECT id FROM visible)
UNION
SELECT i.id FROM issues i WHERE i.id = ANY(@unknown_ids::uuid[]) AND i.project_id IN (SELECT id FROM visible);

-- name: ListAuditEventsForward :many
-- Oldest first; after_at/after_id is the keyset cursor (both NULL on the first page).
SELECT * FROM audit_events
WHERE entity_id = @entity_id
  AND (sqlc.narg(after_at)::timestamptz IS NULL OR (created_at, id) > (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY created_at, id
LIMIT @lim;

-- name: ListAuditEventsBackward :many
SELECT * FROM audit_events
WHERE entity_id = @entity_id
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT @lim;

-- name: ListAuditEventsForwardBatch :many
-- ListAuditEventsForward for each of the given entities (distinct ids) in one
-- statement: the cursor and the limit apply to each entity on its own. Rows
-- come grouped by entity, oldest first.
SELECT sqlc.embed(a)
FROM unnest(@entity_ids::uuid[]) AS ent (id)
CROSS JOIN LATERAL (
    SELECT id FROM audit_events
    WHERE entity_id = ent.id
      AND (sqlc.narg(after_at)::timestamptz IS NULL OR (created_at, id) > (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_id)::uuid))
    ORDER BY created_at, id
    LIMIT @lim
) pick
JOIN audit_events a ON a.id = pick.id
ORDER BY a.entity_id, a.created_at, a.id;

-- name: ListAuditEventsBackwardBatch :many
-- ListAuditEventsBackward for each of the given entities; newest first within
-- each entity.
SELECT sqlc.embed(a)
FROM unnest(@entity_ids::uuid[]) AS ent (id)
CROSS JOIN LATERAL (
    SELECT id FROM audit_events
    WHERE entity_id = ent.id
      AND (sqlc.narg(before_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
    ORDER BY created_at DESC, id DESC
    LIMIT @lim
) pick
JOIN audit_events a ON a.id = pick.id
ORDER BY a.entity_id, a.created_at DESC, a.id DESC;

-- name: DeleteProjectAudit :exec
-- Events of the project, its states and milestones, the issues currently in
-- it and their comments and attachments; all events of a deleted comment or
-- attachment with any event in this project go too (its issue may have moved
-- here from another project).
DELETE FROM audit_events
WHERE entity_id IN (SELECT i.id FROM issues i WHERE i.project_id = @project_id::uuid)
   OR (entity_type IN ('project', 'state', 'milestone') AND audit_events.project_id = @project_id::uuid)
   OR (entity_type = 'comment' AND (
        entity_id IN (SELECT c.id FROM comments c JOIN issues i ON i.id = c.issue_id WHERE i.project_id = @project_id::uuid)
     OR (entity_id IN (SELECT ae.entity_id FROM audit_events ae WHERE ae.entity_type = 'comment' AND ae.project_id = @project_id::uuid)
         AND NOT EXISTS (SELECT 1 FROM comments c WHERE c.id = audit_events.entity_id))))
   OR (entity_type = 'attachment' AND (
        entity_id IN (SELECT a.id FROM attachments a JOIN issues i ON i.id = a.issue_id WHERE i.project_id = @project_id::uuid)
     OR (entity_id IN (SELECT ae.entity_id FROM audit_events ae WHERE ae.entity_type = 'attachment' AND ae.project_id = @project_id::uuid)
         AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.id = audit_events.entity_id))));

-- name: ListAuditEventsByIDs :many
SELECT * FROM audit_events WHERE id = ANY(@ids::uuid[]);
