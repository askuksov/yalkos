package native_test

import (
	"context"
	"strings"
	"testing"

	_ "github.com/askuksov/yalkos/internal/githost/forgejo" // the provider a connection may use
)

const gitConnFields = `id name provider enabled webhookUrl createdAt lastEventAt repositories { id fullName url lastEventAt } events { id event status error }`

type gqlGitConn struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Provider   string `json:"provider"`
	Enabled    bool   `json:"enabled"`
	WebhookURL string `json:"webhookUrl"`
}

func TestGitConnectionsAdmin(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	member := userBrowser(t, s, owner, "MEMBER")

	var created struct {
		Connection gqlGitConn `json:"connection"`
		Secret     string     `json:"secret"`
	}
	owner.do(`mutation($in: CreateGitConnectionInput!) { createGitConnection(input: $in) { connection { `+gitConnFields+` } secret } }`,
		map[string]any{"in": map[string]any{"name": "Forgejo", "provider": "FORGEJO"}}).decode(t, "createGitConnection", &created)
	c := created.Connection
	if !strings.HasPrefix(created.Secret, "yal_wh_") || c.Name != "Forgejo" || c.Provider != "FORGEJO" || !c.Enabled ||
		c.WebhookURL != "http://yalkos.test/api/git/"+c.ID {
		t.Fatalf("created = %+v", created)
	}

	var list []gqlGitConn
	owner.do(`{ gitConnections { `+gitConnFields+` } }`, nil).decode(t, "gitConnections", &list)
	if len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("list = %+v", list)
	}
	if r := owner.do(`{ gitConnections { secret } }`, nil); len(r.Errors) == 0 {
		t.Fatal("a connection exposes its secret")
	}

	var updated gqlGitConn
	owner.do(`mutation($id: ID!) { updateGitConnection(id: $id, input: {name: "F2", enabled: false}) { `+gitConnFields+` } }`,
		map[string]any{"id": c.ID}).decode(t, "updateGitConnection", &updated)
	if updated.Name != "F2" || updated.Enabled {
		t.Fatalf("updated = %+v", updated)
	}
	if r := owner.do(`mutation($id: ID!) { updateGitConnection(id: $id, input: {name: null}) { id } }`, map[string]any{"id": c.ID}); r.code() != "INVALID_INPUT" {
		t.Fatalf("null name: %s", r.raw)
	}
	var secret string
	owner.do(`mutation($id: ID!) { rotateGitConnectionSecret(id: $id) }`, map[string]any{"id": c.ID}).decode(t, "rotateGitConnectionSecret", &secret)
	if secret == created.Secret || !strings.HasPrefix(secret, "yal_wh_") {
		t.Fatalf("rotated secret = %q", secret)
	}

	for name, q := range map[string]string{
		"list":   `{ gitConnections { id } }`,
		"get":    `{ gitConnection(id: "` + c.ID + `") { id } }`,
		"create": `mutation { createGitConnection(input: {name: "x", provider: FORGEJO}) { secret } }`,
		"delete": `mutation { deleteGitConnection(id: "` + c.ID + `") }`,
	} {
		if r := member.do(q, nil); r.code() != "FORBIDDEN" {
			t.Errorf("member %s: %s", name, r.raw)
		}
	}
	var ok bool
	owner.do(`mutation($id: ID!) { deleteGitConnection(id: $id) }`, map[string]any{"id": c.ID}).decode(t, "deleteGitConnection", &ok)
	if r := owner.do(`query($id: ID!) { gitConnection(id: $id) { id } }`, map[string]any{"id": c.ID}); r.code() != "NOT_FOUND" {
		t.Fatalf("after delete: %s", r.raw)
	}
}

func TestIssueDevelopmentField(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	p := createProject(t, owner, "ENG", "Eng")
	i := createIssue(t, owner, map[string]any{"projectId": p.ID, "title": "t"})
	ctx := context.Background()
	var created struct {
		Connection gqlGitConn `json:"connection"`
	}
	owner.do(`mutation { createGitConnection(input: {name: "f", provider: FORGEJO}) { connection { id } } }`, nil).
		decode(t, "createGitConnection", &created)
	connID := created.Connection.ID
	_, err := s.pool.Exec(ctx, `
		WITH r AS (INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at)
		           VALUES ($1, '1', 'acme/app', 'https://f.test/acme/app', now(), now()) RETURNING id),
		     pr AS (INSERT INTO git_pull_requests (repository_id, number, title, state, head_branch, head_sha, url, source_updated_at)
		            SELECT id, 7, 'Do it', 'merged', 'eng-1', 'abc', 'https://f.test/acme/app/pulls/7', now() FROM r RETURNING id),
		     ci AS (INSERT INTO git_ci_runs (repository_id, external_id, name, status, commit_sha, url, source_updated_at)
		            SELECT id, '1', 'ci.yml', 'failed', 'abc', 'https://f.test/run/1', now() FROM r)
		INSERT INTO git_links (issue_id, pull_request_id, source, created_at) SELECT $2::uuid, id, 'pr_branch', now() FROM pr`,
		connID, i.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Development []struct {
			Kind   string  `json:"kind"`
			Number *int    `json:"number"`
			State  *string `json:"state"`
			Branch *string `json:"branch"`
			URL    string  `json:"url"`
			CI     *struct {
				Status string `json:"status"`
				URL    string `json:"url"`
				Runs   []struct {
					Name string `json:"name"`
				} `json:"runs"`
			} `json:"ci"`
		} `json:"development"`
	}
	owner.do(`query($id: String!) { issue(id: $id) { development { kind number state branch url ci { status url runs { name } } } } }`,
		map[string]any{"id": i.ID}).decode(t, "issue", &got)
	d := got.Development
	if len(d) != 1 || d[0].Kind != "PULL_REQUEST" || *d[0].Number != 7 || *d[0].State != "MERGED" || *d[0].Branch != "eng-1" ||
		d[0].CI == nil || d[0].CI.Status != "FAILED" || len(d[0].CI.Runs) != 1 {
		t.Fatalf("development = %+v", d)
	}
}
