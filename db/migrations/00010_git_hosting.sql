-- +goose Up
-- A git hosting that sends webhooks to Yalkos. The secret is plain text: it is
-- the HMAC key every incoming event is checked with.
CREATE TABLE git_connections (
    id           uuid        PRIMARY KEY DEFAULT uuidv7(),
    workspace_id uuid        NOT NULL REFERENCES workspaces (id),
    provider     text        NOT NULL CHECK (provider IN ('forgejo')),
    name         text        NOT NULL,
    secret       text        NOT NULL,
    enabled      boolean     NOT NULL DEFAULT true,
    -- Time of the newest request, whatever its result.
    last_event_at timestamptz,
    created_by   uuid        REFERENCES users (id),
    created_at   timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL
);

-- Repositories are registered by the first verified event; external_id is the
-- hosting's own repository id, so a rename keeps the row.
CREATE TABLE git_repositories (
    id            uuid        PRIMARY KEY DEFAULT uuidv7(),
    connection_id uuid        NOT NULL REFERENCES git_connections (id) ON DELETE CASCADE,
    external_id   text        NOT NULL,
    full_name     text        NOT NULL,
    url           text        NOT NULL,
    created_at    timestamptz NOT NULL,
    updated_at    timestamptz NOT NULL,
    last_event_at timestamptz,
    UNIQUE (connection_id, external_id)
);

CREATE TABLE git_branches (
    id            uuid        PRIMARY KEY DEFAULT uuidv7(),
    repository_id uuid        NOT NULL REFERENCES git_repositories (id) ON DELETE CASCADE,
    name          text        NOT NULL,
    head_sha      text        NOT NULL,
    url           text        NOT NULL,
    deleted_at    timestamptz,
    updated_at    timestamptz NOT NULL,
    UNIQUE (repository_id, name)
);

CREATE TABLE git_commits (
    id            uuid        PRIMARY KEY DEFAULT uuidv7(),
    repository_id uuid        NOT NULL REFERENCES git_repositories (id) ON DELETE CASCADE,
    sha           text        NOT NULL,
    title         text        NOT NULL,
    url           text        NOT NULL,
    author        text        NOT NULL,
    committed_at  timestamptz NOT NULL,
    UNIQUE (repository_id, sha)
);

-- source_updated_at is the hosting's time of the pull request: an event older
-- than the stored state is skipped.
CREATE TABLE git_pull_requests (
    id                uuid        PRIMARY KEY DEFAULT uuidv7(),
    repository_id     uuid        NOT NULL REFERENCES git_repositories (id) ON DELETE CASCADE,
    number            integer     NOT NULL,
    title             text        NOT NULL,
    state             text        NOT NULL CHECK (state IN ('open', 'draft', 'merged', 'closed')),
    head_branch       text        NOT NULL,
    head_sha          text        NOT NULL,
    url               text        NOT NULL,
    source_updated_at timestamptz NOT NULL,
    UNIQUE (repository_id, number)
);

CREATE TABLE git_ci_runs (
    id                uuid        PRIMARY KEY DEFAULT uuidv7(),
    repository_id     uuid        NOT NULL REFERENCES git_repositories (id) ON DELETE CASCADE,
    external_id       text        NOT NULL,
    name              text        NOT NULL,
    status            text        NOT NULL CHECK (status IN ('queued', 'running', 'passed', 'failed', 'canceled', 'skipped')),
    commit_sha        text        NOT NULL,
    url               text        NOT NULL,
    source_updated_at timestamptz NOT NULL,
    UNIQUE (repository_id, external_id)
);
CREATE INDEX git_ci_runs_commit ON git_ci_runs (repository_id, commit_sha);

-- A mention: one issue, milestone or comment and one branch, commit or pull
-- request, with where the mention was found.
CREATE TABLE git_links (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    issue_id        uuid        REFERENCES issues (id) ON DELETE CASCADE,
    milestone_id    uuid        REFERENCES milestones (id) ON DELETE CASCADE,
    comment_id      uuid        REFERENCES comments (id) ON DELETE CASCADE,
    branch_id       uuid        REFERENCES git_branches (id) ON DELETE CASCADE,
    commit_id       uuid        REFERENCES git_commits (id) ON DELETE CASCADE,
    pull_request_id uuid        REFERENCES git_pull_requests (id) ON DELETE CASCADE,
    source          text        NOT NULL CHECK (source IN ('branch', 'commit', 'pr_title', 'pr_body', 'pr_branch')),
    created_at      timestamptz NOT NULL,
    CHECK (num_nonnulls(issue_id, milestone_id, comment_id) = 1),
    CHECK (num_nonnulls(branch_id, commit_id, pull_request_id) = 1),
    UNIQUE NULLS NOT DISTINCT (issue_id, milestone_id, comment_id, branch_id, commit_id, pull_request_id, source)
);
CREATE INDEX git_links_issue ON git_links (issue_id) WHERE issue_id IS NOT NULL;
CREATE INDEX git_links_milestone ON git_links (milestone_id) WHERE milestone_id IS NOT NULL;
CREATE INDEX git_links_comment ON git_links (comment_id) WHERE comment_id IS NOT NULL;
CREATE INDEX git_links_branch ON git_links (branch_id) WHERE branch_id IS NOT NULL;
CREATE INDEX git_links_commit ON git_links (commit_id) WHERE commit_id IS NOT NULL;
CREATE INDEX git_links_pull_request ON git_links (pull_request_id) WHERE pull_request_id IS NOT NULL;

-- Every incoming request of a known connection: the inbox of the worker and
-- the event log of the settings page. A rejected request keeps no delivery id
-- (it is not signed, so it must not block the genuine delivery) and no payload;
-- the payload is the raw body, parsed by the worker.
CREATE TABLE git_events (
    id            uuid        PRIMARY KEY DEFAULT uuidv7(),
    connection_id uuid        NOT NULL REFERENCES git_connections (id) ON DELETE CASCADE,
    delivery_id   text,
    event         text        NOT NULL,
    repository    text,
    status        text        NOT NULL CHECK (status IN ('pending', 'processed', 'ignored', 'rejected', 'failed')),
    error         text,
    payload       bytea,
    received_at   timestamptz NOT NULL,
    processed_at  timestamptz,
    UNIQUE (connection_id, delivery_id)
);
CREATE INDEX git_events_connection ON git_events (connection_id, received_at DESC);

-- +goose Down
DROP TABLE git_events;
DROP TABLE git_links;
DROP TABLE git_ci_runs;
DROP TABLE git_pull_requests;
DROP TABLE git_commits;
DROP TABLE git_branches;
DROP TABLE git_repositories;
DROP TABLE git_connections;
