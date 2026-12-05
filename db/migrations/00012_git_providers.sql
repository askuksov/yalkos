-- +goose Up
-- GitHub, GitLab and Bitbucket join Forgejo as git hostings.
ALTER TABLE git_connections DROP CONSTRAINT git_connections_provider_check;
ALTER TABLE git_connections ADD CONSTRAINT git_connections_provider_check
    CHECK (provider IN ('forgejo', 'github', 'gitlab', 'bitbucket'));

-- +goose Down
DELETE FROM git_connections WHERE provider <> 'forgejo';
ALTER TABLE git_connections DROP CONSTRAINT git_connections_provider_check;
ALTER TABLE git_connections ADD CONSTRAINT git_connections_provider_check
    CHECK (provider IN ('forgejo'));
