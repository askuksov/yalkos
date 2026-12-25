-- +goose Up
-- workspace: every workspace user sees the project; private: only its members
-- and the Owner/Admins.
ALTER TABLE projects ADD COLUMN visibility text NOT NULL DEFAULT 'workspace'
    CHECK (visibility IN ('workspace', 'private'));

-- The one rule for who can see a project, in two forms that must agree.
-- sees_all is true for the Owner, Admins and system paths.

-- Scalar form: use it to check one project row. The EXISTS keeps the planner
-- from inlining it, so it runs once per row it filters.
-- +goose StatementBegin
CREATE FUNCTION can_see_project(project_id uuid, visibility text, viewer uuid, sees_all boolean)
RETURNS boolean
LANGUAGE sql STABLE
AS $$
    SELECT can_see_project.sees_all
        OR can_see_project.visibility = 'workspace'
        OR EXISTS (
            SELECT 1 FROM project_members m
            WHERE m.project_id = can_see_project.project_id AND m.user_id = can_see_project.viewer
        )
$$;
-- +goose StatementEnd

-- Set form: use it for lists, counts and search, as
-- project_id IN (SELECT * FROM visible_project_ids(viewer, sees_all)); called
-- in FROM it is inlined and uses project_members_user.
-- +goose StatementBegin
CREATE FUNCTION visible_project_ids(viewer uuid, sees_all boolean)
RETURNS SETOF uuid
LANGUAGE sql STABLE
AS $$
    SELECT p.id FROM projects p
    WHERE visible_project_ids.sees_all
        OR p.visibility = 'workspace'
        OR EXISTS (
            SELECT 1 FROM project_members m
            WHERE m.project_id = p.id AND m.user_id = visible_project_ids.viewer
        )
$$;
-- +goose StatementEnd

-- The projects a user belongs to (the primary key leads with project_id).
CREATE INDEX project_members_user ON project_members (user_id);

-- +goose Down
DROP INDEX project_members_user;
DROP FUNCTION visible_project_ids(uuid, boolean);
DROP FUNCTION can_see_project(uuid, text, uuid, boolean);
ALTER TABLE projects DROP COLUMN visibility;
