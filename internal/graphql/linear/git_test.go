package linear_test

import (
	"context"
	"testing"
)

// Pull requests and commits linked to an issue are attachments with the
// provider as source type; branches are not.
func TestLinearAttachmentsIncludeGit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := e.project(t, "ENG", "Eng")
	i := e.issue(t, p, "t")
	_, err := e.pool.Exec(ctx, `
		WITH c AS (INSERT INTO git_connections (workspace_id, provider, name, secret, created_at, updated_at)
		           VALUES ((SELECT id FROM workspaces LIMIT 1), 'forgejo', 'f', 's', now(), now()) RETURNING id),
		     r AS (INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at)
		           SELECT id, '1', 'acme/app', 'https://f.test/acme/app', now(), now() FROM c RETURNING id),
		     pr AS (INSERT INTO git_pull_requests (repository_id, number, title, state, head_branch, head_sha, url, source_updated_at)
		            SELECT id, 7, 'Do it', 'merged', 'eng-1', 'abc', 'https://f.test/acme/app/pulls/7', '2026-02-01T10:00:00Z' FROM r RETURNING id),
		     cm AS (INSERT INTO git_commits (repository_id, sha, title, url, author, committed_at)
		            SELECT id, '3f2a1c0d9e', 'Parse it', 'https://f.test/acme/app/commit/3f2a1c0d9e', 'Ann', '2026-02-01T09:00:00Z' FROM r RETURNING id),
		     br AS (INSERT INTO git_branches (repository_id, name, head_sha, url, updated_at)
		            SELECT id, 'eng-1', 'abc', 'https://f.test/acme/app/src/branch/eng-1', now() FROM r RETURNING id),
		     l1 AS (INSERT INTO git_links (issue_id, pull_request_id, source, created_at) SELECT $1::uuid, id, 'pr_branch', now() FROM pr),
		     l2 AS (INSERT INTO git_links (issue_id, branch_id, source, created_at) SELECT $1::uuid, id, 'branch', now() FROM br)
		INSERT INTO git_links (issue_id, commit_id, source, created_at) SELECT $1::uuid, id, 'commit', now() FROM cm`, i.ID)
	if err != nil {
		t.Fatal(err)
	}
	type node struct {
		ID, Title, URL, CreatedAt, UpdatedAt string
		SourceType, Subtitle                 *string
		Metadata                             map[string]any
		Creator                              *struct{ ID string }
		Issue                                struct{ ID string }
	}
	var out struct {
		Issue struct {
			Attachments struct{ Nodes []node }
			Named       struct{ Nodes []node }
		}
	}
	e.gql(t, e.ownerKey, `query($id: String!) { issue(id: $id) {
		attachments { nodes { id title url createdAt updatedAt sourceType subtitle metadata creator { id } issue { id } } }
		named: attachments(filter: { title: { eq: "Do it" } }) { nodes { id title } } } }`,
		map[string]any{"id": i.ID.String()}).ok(t, &out)
	nodes := out.Issue.Attachments.Nodes
	if len(nodes) != 2 {
		t.Fatalf("attachments = %+v", nodes)
	}
	byTitle := map[string]node{}
	for _, n := range nodes {
		byTitle[n.Title] = n
	}
	pr, cm := byTitle["Do it"], byTitle["Parse it"]
	if pr.SourceType == nil || *pr.SourceType != "forgejo" || pr.Subtitle == nil || *pr.Subtitle != "merged" ||
		pr.URL != "https://f.test/acme/app/pulls/7" || pr.Metadata["number"] != float64(7) || pr.Metadata["state"] != "merged" ||
		pr.Metadata["kind"] != "pull_request" || pr.Metadata["repository"] != "acme/app" || pr.Creator != nil ||
		pr.Issue.ID != i.ID.String() || pr.CreatedAt != "2026-02-01T10:00:00.000Z" || pr.UpdatedAt != pr.CreatedAt {
		t.Fatalf("pull request = %+v", pr)
	}
	if cm.SourceType == nil || *cm.SourceType != "forgejo" || cm.Subtitle == nil || *cm.Subtitle != "3f2a1c0" ||
		cm.Metadata["sha"] != "3f2a1c0d9e" || cm.Metadata["kind"] != "commit" {
		t.Fatalf("commit = %+v", cm)
	}
	if n := out.Issue.Named.Nodes; len(n) != 1 || n[0].Title != "Do it" {
		t.Fatalf("filtered = %+v", n)
	}
}

// The source type of a git attachment is the provider of its connection.
func TestAttachmentSourceTypeIsProvider(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := e.project(t, "ENG", "Eng")
	i := e.issue(t, p, "t")
	_, err := e.pool.Exec(ctx, `
		WITH c AS (INSERT INTO git_connections (workspace_id, provider, name, secret, created_at, updated_at)
		           VALUES ((SELECT id FROM workspaces LIMIT 1), 'github', 'g', 's', now(), now()) RETURNING id),
		     r AS (INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at)
		           SELECT id, '1', 'acme/app', 'https://github.test/acme/app', now(), now() FROM c RETURNING id),
		     pr AS (INSERT INTO git_pull_requests (repository_id, number, title, state, head_branch, head_sha, url, source_updated_at)
		            SELECT id, 7, 'Do it', 'open', 'eng-1', 'abc', 'https://github.test/acme/app/pull/7', '2026-02-01T10:00:00Z' FROM r RETURNING id),
		     cm AS (INSERT INTO git_commits (repository_id, sha, title, url, author, committed_at)
		            SELECT id, '3f2a1c0d9e', 'Parse it', 'https://github.test/acme/app/commit/3f2a1c0d9e', 'Ann', '2026-02-01T09:00:00Z' FROM r RETURNING id),
		     l1 AS (INSERT INTO git_links (issue_id, pull_request_id, source, created_at) SELECT $1::uuid, id, 'pr_branch', now() FROM pr)
		INSERT INTO git_links (issue_id, commit_id, source, created_at) SELECT $1::uuid, id, 'commit', now() FROM cm`, i.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Issue struct {
			Attachments struct {
				Nodes []struct{ SourceType *string }
			}
		}
	}
	e.gql(t, e.ownerKey, `query($id: String!) { issue(id: $id) { attachments { nodes { sourceType } } } }`,
		map[string]any{"id": i.ID.String()}).ok(t, &out)
	nodes := out.Issue.Attachments.Nodes
	if len(nodes) != 2 {
		t.Fatalf("attachments = %+v", nodes)
	}
	for _, n := range nodes {
		if n.SourceType == nil || *n.SourceType != "github" {
			t.Fatalf("sourceType = %v, want github", n.SourceType)
		}
	}
}
