-- name: ListGitConnections :many
-- With the number of repositories.
SELECT c.id, c.provider, c.name, c.enabled, c.created_at, c.updated_at,
       (SELECT count(*) FROM git_repositories r WHERE r.connection_id = c.id)::integer AS repositories,
       c.last_event_at
FROM git_connections c
ORDER BY c.created_at DESC, c.id DESC;

-- name: GetGitConnection :one
SELECT c.id, c.provider, c.name, c.enabled, c.created_at, c.updated_at,
       (SELECT count(*) FROM git_repositories r WHERE r.connection_id = c.id)::integer AS repositories,
       c.last_event_at
FROM git_connections c
WHERE c.id = $1;

-- name: GetGitConnectionForUpdate :one
SELECT * FROM git_connections WHERE id = $1 FOR UPDATE;

-- name: GetGitConnectionForNoKeyUpdate :one
-- For edits (Update, RotateSecret), which never change the key: unlike FOR
-- UPDATE it does not wait for the key share of events being applied.
SELECT * FROM git_connections WHERE id = $1 FOR NO KEY UPDATE;

-- name: CountGitConnections :one
SELECT count(*) FROM git_connections;

-- name: LockWorkspaceForGit :exec
-- Serializes creations so the per-workspace limit holds under concurrency.
SELECT id FROM workspaces LIMIT 1 FOR NO KEY UPDATE;

-- name: CreateGitConnection :one
INSERT INTO git_connections (workspace_id, provider, name, secret, created_by, created_at, updated_at)
VALUES ((SELECT id FROM workspaces LIMIT 1), @provider, @name, @secret, @created_by, @now, @now)
RETURNING id;

-- name: UpdateGitConnection :exec
UPDATE git_connections SET name = @name, enabled = @enabled, secret = @secret, updated_at = @now
WHERE id = @id;

-- name: DeleteGitConnection :exec
DELETE FROM git_connections WHERE id = $1;

-- name: GetGitConnectionForReceive :one
-- Locks the connection row (KEY SHARE) so a deletion waits for the request;
-- TouchGitConnection, which follows, serializes the requests of one connection.
SELECT id, provider, secret, enabled FROM git_connections WHERE id = $1 FOR KEY SHARE;

-- name: TouchGitConnection :exec
UPDATE git_connections SET last_event_at = @now WHERE id = @id;

-- name: InsertGitEvent :one
-- No row when the delivery id was seen before (a duplicate delivery).
INSERT INTO git_events (connection_id, delivery_id, event, status, error, payload, received_at)
VALUES (@connection_id, @delivery_id, @event, @status, @error, @payload, @received_at)
ON CONFLICT (connection_id, delivery_id) DO NOTHING
RETURNING id;

-- name: LockGitConnectionOfEvent :one
-- Taken before the event is locked: Delete locks the connection and then its
-- events (by the cascade), so apply must lock in the same order. No row when
-- the event or its connection is gone. KEY SHARE conflicts with Delete only,
-- not with TouchGitConnection or with Update and RotateSecret, which take NO
-- KEY UPDATE.
SELECT id FROM git_connections WHERE id = (SELECT connection_id FROM git_events WHERE git_events.id = $1) FOR KEY SHARE;

-- name: GetGitEventForApply :one
-- Run after LockGitConnectionOfEvent.
SELECT e.id, e.connection_id, e.event, e.status, e.payload, c.provider
FROM git_events e JOIN git_connections c ON c.id = e.connection_id
WHERE e.id = $1
FOR UPDATE OF e;

-- name: FinishGitEvent :exec
UPDATE git_events SET status = @status, error = @error, repository = coalesce(@repository, repository), processed_at = @now
WHERE id = @id;

-- name: RequeueGitEvent :execrows
-- Only a failed event goes back to pending.
UPDATE git_events SET status = 'pending', error = NULL, processed_at = NULL
WHERE id = @id AND status = 'failed';

-- name: GetGitEventStatus :one
SELECT status FROM git_events WHERE id = $1;

-- name: DeleteOldGitEvents :execrows
DELETE FROM git_events WHERE status <> 'pending' AND received_at < @before;

-- name: UpsertGitRepository :one
INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at, last_event_at)
VALUES (@connection_id, @external_id, @full_name, @url, @now, @now, @now)
ON CONFLICT (connection_id, external_id) DO UPDATE
SET full_name = excluded.full_name, url = excluded.url, updated_at = excluded.updated_at, last_event_at = excluded.last_event_at
RETURNING id;

-- name: UpsertGitBranch :one
INSERT INTO git_branches (repository_id, name, head_sha, url, updated_at)
VALUES (@repository_id, @name, @head_sha, @url, @now)
ON CONFLICT (repository_id, name) DO UPDATE
SET head_sha = excluded.head_sha, url = excluded.url, deleted_at = NULL, updated_at = excluded.updated_at
RETURNING id;

-- name: GetGitBranchHead :one
-- The head of a stored branch, deleted or not; no row for an unknown branch.
SELECT head_sha FROM git_branches WHERE repository_id = @repository_id AND name = @name;

-- name: CompleteGitPullRequestHeads :exec
-- Gives the pull requests of a branch that hold an abbreviated head the full
-- one (SHA-1 or SHA-256), when it starts with that head. A head shorter than 7
-- characters, an empty one included, is no reliable start of a commit.
UPDATE git_pull_requests SET head_sha = @full_sha::text
WHERE repository_id = @repository_id AND head_branch = @name
  AND length(head_sha) >= 7 AND length(head_sha) < length(@full_sha::text)
  AND starts_with(@full_sha::text, head_sha);

-- name: DeleteGitBranch :exec
UPDATE git_branches SET deleted_at = @now, updated_at = @now
WHERE repository_id = @repository_id AND name = @name AND deleted_at IS NULL;

-- name: InsertGitCommit :one
-- No row when the commit was seen before.
INSERT INTO git_commits (repository_id, sha, title, url, author, committed_at)
VALUES (@repository_id, @sha, @title, @url, @author, @committed_at)
ON CONFLICT (repository_id, sha) DO NOTHING
RETURNING id;

-- name: GetGitPullRequestForUpdate :one
SELECT id, source_updated_at FROM git_pull_requests WHERE repository_id = @repository_id AND number = @number FOR UPDATE;

-- name: UpsertGitPullRequest :one
-- An abbreviated head that starts the stored full one names the same commit:
-- the full one is kept, so its CI runs are still found. An empty head (a
-- GitLab webhook without its last commit) keeps the stored one.
INSERT INTO git_pull_requests (repository_id, number, title, state, head_branch, head_sha, url, source_updated_at)
VALUES (@repository_id, @number, @title, @state, @head_branch, @head_sha, @url, @source_updated_at)
ON CONFLICT (repository_id, number) DO UPDATE
SET title = excluded.title, state = excluded.state, head_branch = excluded.head_branch,
    head_sha = CASE
        WHEN excluded.head_sha = '' THEN git_pull_requests.head_sha
        WHEN length(excluded.head_sha) < length(git_pull_requests.head_sha) AND excluded.head_sha <> ''
             AND starts_with(git_pull_requests.head_sha, excluded.head_sha)
        THEN git_pull_requests.head_sha
        ELSE excluded.head_sha
    END,
    url = excluded.url, source_updated_at = excluded.source_updated_at
RETURNING id;

-- name: DeleteGitPullRequestLinks :exec
DELETE FROM git_links WHERE pull_request_id = $1;

-- name: UpsertGitCIRun :exec
-- An older report of the run than the stored one changes nothing. Two reports
-- of the same moment keep the higher-ranked status (queued, running, then a
-- final one), so a late "pending" does not set a started run back; on equal
-- rank the later delivery wins.
INSERT INTO git_ci_runs (repository_id, external_id, name, kind, status, commit_sha, url, source_updated_at)
VALUES (@repository_id, @external_id, @name, @kind, @status, @commit_sha, @url, @source_updated_at)
ON CONFLICT (repository_id, external_id) DO UPDATE
SET name = excluded.name, kind = excluded.kind, status = excluded.status, commit_sha = excluded.commit_sha,
    url = excluded.url, source_updated_at = excluded.source_updated_at
WHERE git_ci_runs.source_updated_at < excluded.source_updated_at
   OR (git_ci_runs.source_updated_at = excluded.source_updated_at
       AND (CASE excluded.status WHEN 'queued' THEN 0 WHEN 'running' THEN 1 ELSE 2 END)
        >= (CASE git_ci_runs.status WHEN 'queued' THEN 0 WHEN 'running' THEN 1 ELSE 2 END));

-- name: InsertGitLink :exec
INSERT INTO git_links (issue_id, milestone_id, comment_id, branch_id, commit_id, pull_request_id, source, created_at)
VALUES (@issue_id, @milestone_id, @comment_id, @branch_id, @commit_id, @pull_request_id, @source, @now)
ON CONFLICT DO NOTHING;

-- name: GitMentionComment :one
-- A comment whose issue is not deleted.
SELECT c.id FROM comments c JOIN issues i ON i.id = c.issue_id
WHERE c.id = $1 AND i.deleted_at IS NULL;

-- name: GitMentionMilestone :one
SELECT id FROM milestones WHERE id = $1;

-- name: GitLinkedObjects :many
-- The branches, commits and pull requests linked to the given issues,
-- milestones and comments: one row per target and object. A deleted branch is
-- left out unless an open or draft pull request of its repository uses it.
WITH l AS (
    SELECT coalesce(issue_id, milestone_id, comment_id)::uuid AS target_id, branch_id, commit_id, pull_request_id
    FROM git_links
    WHERE issue_id = ANY (@issue_ids::uuid[]) OR milestone_id = ANY (@milestone_ids::uuid[])
       OR comment_id = ANY (@comment_ids::uuid[])
)
SELECT DISTINCT l.target_id, 'pull_request'::text AS kind, p.id AS object_id, r.id AS repository_id,
       r.full_name AS repository, r.url AS repository_url, p.title, p.head_branch AS branch, p.head_sha AS sha,
       p.number, p.state, p.url, p.source_updated_at AS at, gc.provider
FROM l JOIN git_pull_requests p ON p.id = l.pull_request_id JOIN git_repositories r ON r.id = p.repository_id
JOIN git_connections gc ON gc.id = r.connection_id
UNION
SELECT DISTINCT l.target_id, 'branch'::text, b.id, r.id, r.full_name, r.url, b.name, b.name, b.head_sha,
       0, ''::text, b.url, b.updated_at, gc.provider
FROM l JOIN git_branches b ON b.id = l.branch_id JOIN git_repositories r ON r.id = b.repository_id
JOIN git_connections gc ON gc.id = r.connection_id
WHERE b.deleted_at IS NULL OR EXISTS (
    SELECT 1 FROM git_pull_requests p
    WHERE p.repository_id = b.repository_id AND p.head_branch = b.name AND p.state IN ('open', 'draft'))
UNION
SELECT DISTINCT l.target_id, 'commit'::text, c.id, r.id, r.full_name, r.url, c.title, ''::text, c.sha,
       0, ''::text, c.url, c.committed_at, gc.provider
FROM l JOIN git_commits c ON c.id = l.commit_id JOIN git_repositories r ON r.id = c.repository_id
JOIN git_connections gc ON gc.id = r.connection_id;

-- name: GitCIRunsForCommits :many
-- The newest report of every workflow run and every commit status on the
-- given commits of the given repositories (the caller keeps the pairs it
-- asked for). A status and a run of the same name are two reports.
SELECT DISTINCT ON (g.repository_id, g.commit_sha, g.kind, g.name) g.repository_id, g.commit_sha, g.name, g.status, g.url
FROM git_ci_runs g
WHERE g.repository_id = ANY (@repository_ids::uuid[]) AND g.commit_sha = ANY (@shas::text[])
ORDER BY g.repository_id, g.commit_sha, g.kind, g.name, g.source_updated_at DESC, g.id DESC;

-- name: ListGitRepositories :many
SELECT id, full_name, url, last_event_at FROM git_repositories
WHERE connection_id = $1 ORDER BY full_name, id;

-- name: ListGitEvents :many
SELECT id, received_at, event, repository, status, error FROM git_events
WHERE connection_id = @connection_id ORDER BY received_at DESC, id DESC LIMIT @max_rows;

-- name: GetGitEvent :one
SELECT id, received_at, event, repository, status, error FROM git_events WHERE id = $1;

-- name: GitConnectionEnabled :one
SELECT enabled FROM git_connections WHERE id = $1;

-- name: UpsertGitCIRunLegacy :exec
-- A report of the older kind replaces only a strictly older stored report, so
-- it never overrides a newer kind's report of the same moment.
INSERT INTO git_ci_runs (repository_id, external_id, name, kind, status, commit_sha, url, source_updated_at)
VALUES (@repository_id, @external_id, @name, @kind, @status, @commit_sha, @url, @source_updated_at)
ON CONFLICT (repository_id, external_id) DO UPDATE
SET name = excluded.name, kind = excluded.kind, status = excluded.status, commit_sha = excluded.commit_sha,
    url = excluded.url, source_updated_at = excluded.source_updated_at
WHERE git_ci_runs.source_updated_at < excluded.source_updated_at;

-- name: LiveGitTargets :many
-- The issues and milestones linked to the given branches (by name), pull
-- requests (by number) and commits (by sha) of a repository, and to its
-- branches and pull requests whose head is one of the shas (the commits CI
-- runs report on). A link to a comment counts for the comment's issue. Each
-- row has an issue or a milestone, with its project. One join per kind of
-- object, so each finds its links through its own index.
SELECT DISTINCT i.id AS issue_id, m.id AS milestone_id, coalesce(i.project_id, m.project_id)::uuid AS project_id
FROM (
    SELECT l.issue_id, l.milestone_id, l.comment_id
    FROM git_branches b JOIN git_links l ON l.branch_id = b.id
    WHERE b.repository_id = @repository_id
      AND (b.name = ANY (@branch_names::text[]) OR b.head_sha = ANY (@shas::text[]))
    UNION
    SELECT l.issue_id, l.milestone_id, l.comment_id
    FROM git_commits gc JOIN git_links l ON l.commit_id = gc.id
    WHERE gc.repository_id = @repository_id AND gc.sha = ANY (@shas::text[])
    UNION
    SELECT l.issue_id, l.milestone_id, l.comment_id
    FROM git_pull_requests p JOIN git_links l ON l.pull_request_id = p.id
    WHERE p.repository_id = @repository_id
      AND (p.number = ANY (@pr_numbers::int[]) OR p.head_sha = ANY (@shas::text[]))
) t
LEFT JOIN comments c ON c.id = t.comment_id
LEFT JOIN issues i ON i.id = coalesce(t.issue_id, c.issue_id)
LEFT JOIN milestones m ON m.id = t.milestone_id;
