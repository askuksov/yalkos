-- +goose Up
-- What a CI report is: a workflow run, or a commit status a CI system set on a
-- commit. A status and a run may share a name, so they are kept apart.
ALTER TABLE git_ci_runs ADD COLUMN kind text NOT NULL DEFAULT 'run' CHECK (kind IN ('run', 'status'));

-- Reports stored before the column are told apart by their external id:
-- GitHub statuses start with "status:", Bitbucket reports only build statuses.
UPDATE git_ci_runs g SET kind = 'status'
FROM git_repositories r JOIN git_connections c ON c.id = r.connection_id
WHERE r.id = g.repository_id
  AND ((c.provider = 'github' AND g.external_id LIKE 'status:%') OR c.provider = 'bitbucket');

-- +goose Down
ALTER TABLE git_ci_runs DROP COLUMN kind;
