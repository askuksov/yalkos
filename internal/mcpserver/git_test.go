package mcpserver

import (
	"context"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/issue"
)

func TestMCPGetIssueDevelopment(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := e.project(t, "YLK", "App")
	i := e.issue(t, issue.CreateInput{ProjectID: &p.ID, Title: "Linked"})
	_, err := e.pool.Exec(ctx, `
		WITH c AS (INSERT INTO git_connections (workspace_id, provider, name, secret, created_at, updated_at)
		           VALUES ((SELECT id FROM workspaces LIMIT 1), 'forgejo', 'f', 's', now(), now()) RETURNING id),
		     r AS (INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at)
		           SELECT id, '1', 'acme/app', 'https://f.test/acme/app', now(), now() FROM c RETURNING id),
		     pr AS (INSERT INTO git_pull_requests (repository_id, number, title, state, head_branch, head_sha, url, source_updated_at)
		            SELECT id, 7, 'Do it', 'open', 'ylk-1', 'abc', 'https://f.test/acme/app/pulls/7', now() FROM r RETURNING id),
		     ci AS (INSERT INTO git_ci_runs (repository_id, external_id, name, status, commit_sha, url, source_updated_at)
		            SELECT id, '1', 'ci.yml', 'passed', 'abc', 'https://f.test/run/1', now() FROM r)
		INSERT INTO git_links (issue_id, pull_request_id, source, created_at) SELECT $1::uuid, id, 'pr_branch', now() FROM pr`, i.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Development []struct{ Kind, Ref, Title, State, CI, URL string }
	}
	decode(t, e.ok(t, "get_issue", map[string]any{"issue": "YLK-1"}), &out)
	d := out.Development
	if len(d) != 1 || d[0].Kind != "pull_request" || d[0].Ref != "#7" || d[0].Title != "Do it" || d[0].State != "open" ||
		d[0].CI != "passed" || d[0].URL != "https://f.test/acme/app/pulls/7" {
		t.Fatalf("development = %+v", d)
	}
	var none struct {
		Development []any `json:"development"`
	}
	e.issue(t, issue.CreateInput{ProjectID: &p.ID, Title: "Plain"})
	decode(t, e.ok(t, "get_issue", map[string]any{"issue": "YLK-2"}), &none)
	if none.Development != nil {
		t.Fatalf("plain issue development = %v", none.Development)
	}
}
