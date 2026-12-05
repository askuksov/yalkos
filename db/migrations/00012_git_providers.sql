-- +goose Up
-- GitHub, GitLab and Bitbucket join Forgejo as git hostings.
ALTER TABLE git_connections DROP CONSTRAINT git_connections_provider_check;
ALTER TABLE git_connections ADD CONSTRAINT git_connections_provider_check
    CHECK (provider IN ('forgejo', 'github', 'gitlab', 'bitbucket'));

-- Pull requests of a branch are looked up by repository and head branch.
CREATE INDEX git_pull_requests_branch ON git_pull_requests (repository_id, head_branch);

-- +goose Down
DROP INDEX git_pull_requests_branch;
DELETE FROM git_connections WHERE provider <> 'forgejo';
ALTER TABLE git_connections DROP CONSTRAINT git_connections_provider_check;
ALTER TABLE git_connections ADD CONSTRAINT git_connections_provider_check
    CHECK (provider IN ('forgejo'));
