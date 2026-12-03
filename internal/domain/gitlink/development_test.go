package gitlink_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/githost"
)

func (h *hookEnv) development(t *testing.T, issueID uuid.UUID) []gitlink.Item {
	t.Helper()
	m, err := h.svc.DevelopmentForIssues(context.Background(), []uuid.UUID{issueID})
	if err != nil {
		t.Fatal(err)
	}
	return m[issueID]
}

func describe(items []gitlink.Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		switch it.Kind {
		case gitlink.ItemPullRequest:
			out[i] = fmt.Sprintf("pr #%d %s", it.Number, it.State)
		case gitlink.ItemBranch:
			out[i] = "branch " + it.Branch
		default:
			out[i] = "commit " + it.SHA
		}
		if it.CI != nil {
			out[i] += " ci:" + string(it.CI.Status)
		}
	}
	return out
}

func ciRun(id int, name, sha, action string, updated time.Time) map[string]any {
	return map[string]any{"action": action, "run": map[string]any{
		"id": id, "repository": repo1, "workflow_id": name, "commit_sha": sha,
		"html_url": fmt.Sprintf("https://forgejo.test/acme/app/actions/runs/%d", id), "updated": updated,
	}}
}

func TestDevelopmentOrderAndDedup(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.send(t, "push", push(repo1, "eng-1-x", "c2", commitOf("c1", "ENG-1 one"), commitOf("c2", "ENG-1 two")))
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{title: "ENG-1", head: "eng-1-x", updated: t0}))
	h.send(t, "pull_request", pullRequest(repo1, 8, prOpts{action: "closed", merged: true, title: "ENG-1 later", head: "y", updated: t0.Add(time.Hour)}))
	got := describe(h.development(t, i.ID))
	want := []string{"pr #8 merged", "pr #7 open", "branch eng-1-x", "commit c2", "commit c1"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("items = %q, want %q", got, want)
	}
	items := h.development(t, i.ID)
	pr, br := items[1], items[2]
	if pr.Title != "ENG-1" || pr.URL != "https://forgejo.test/acme/app/pulls/7" || pr.Repository != "acme/app" ||
		pr.RepositoryURL != "https://forgejo.test/acme/app" || pr.Branch != "eng-1-x" {
		t.Fatalf("pr = %+v", pr)
	}
	if br.URL != "https://forgejo.test/acme/app/src/branch/eng-1-x" {
		t.Fatalf("branch url = %q", br.URL)
	}
}

func TestDeletedBranchHidden(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	h.send(t, "create", refEvent(repo1, "eng-1-a"))
	h.send(t, "create", refEvent(repo1, "eng-1-b"))
	h.send(t, "pull_request", pullRequest(repo1, 3, prOpts{title: "x", head: "eng-1-b"}))
	h.send(t, "delete", deleteEvent(repo1, "eng-1-a"))
	h.send(t, "delete", deleteEvent(repo1, "eng-1-b"))
	got := describe(h.development(t, i.ID))
	if fmt.Sprint(got) != fmt.Sprint([]string{"pr #3 open", "branch eng-1-b"}) {
		t.Fatalf("items = %q", got)
	}
}

func TestCISummaryWorst(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.send(t, "push", push(repo1, "main", "c1", commitOf("c1", "ENG-1")))
	h.send(t, "action_run_success", ciRun(1, "lint.yml", "c1", "success", t0))
	h.send(t, "action_run_failure", ciRun(2, "test.yml", "c1", "failure", t0))
	items := h.development(t, i.ID)
	if fmt.Sprint(describe(items)) != fmt.Sprint([]string{"commit c1 ci:failed"}) {
		t.Fatalf("items = %q", describe(items))
	}
	ci := items[0].CI
	if ci.URL != "https://forgejo.test/acme/app/actions/runs/2" || len(ci.Runs) != 2 ||
		ci.Runs[0].Name != "lint.yml" || ci.Runs[0].Status != githost.CIPassed {
		t.Fatalf("ci = %+v", ci)
	}
	// A rerun of the failed workflow passes: the commit is green.
	h.send(t, "action_run_recover", ciRun(3, "test.yml", "c1", "recover", t0.Add(time.Minute)))
	if got := describe(h.development(t, i.ID)); fmt.Sprint(got) != fmt.Sprint([]string{"commit c1 ci:passed"}) {
		t.Fatalf("after rerun = %q", got)
	}
}

func TestDevelopmentOfMilestonesAndComments(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	var commentID, milestoneID uuid.UUID
	if err := h.pool.QueryRow(ctx, `INSERT INTO comments (issue_id, author_id, body, created_at, updated_at)
		VALUES ($1, $2, 'c', now(), now()) RETURNING id`, i.ID, h.users.Admin.ID).Scan(&commentID); err != nil {
		t.Fatal(err)
	}
	if err := h.pool.QueryRow(ctx, `INSERT INTO milestones (project_id, name, sort_order, created_at, updated_at)
		VALUES ($1, 'm', 1, now(), now()) RETURNING id`, i.ProjectID).Scan(&milestoneID); err != nil {
		t.Fatal(err)
	}
	h.send(t, "push", push(repo1, "main", "c1", commitOf("c1", "See http://yalkos.test/issue/ENG-1#comment-"+commentID.String())))
	h.send(t, "pull_request", pullRequest(repo1, 4, prOpts{title: "x", body: "http://yalkos.test/p/ENG/milestones/" + milestoneID.String(), head: "z"}))
	cs, err := h.svc.DevelopmentForComments(ctx, []uuid.UUID{commentID})
	if err != nil || fmt.Sprint(describe(cs[commentID])) != fmt.Sprint([]string{"commit c1"}) {
		t.Fatalf("comment items = %v, %v", describe(cs[commentID]), err)
	}
	ms, err := h.svc.DevelopmentForMilestones(ctx, []uuid.UUID{milestoneID})
	if err != nil || fmt.Sprint(describe(ms[milestoneID])) != fmt.Sprint([]string{"pr #4 open"}) {
		t.Fatalf("milestone items = %v, %v", describe(ms[milestoneID]), err)
	}
	if got := h.development(t, i.ID); len(got) != 0 {
		t.Fatalf("issue items = %q", describe(got))
	}
}

func TestRepositoriesAndEvents(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	h.send(t, "push", push(repo1, "main", "c1"))
	h.send(t, "issues", map[string]any{})
	repos, err := h.svc.Repositories(ctx, h.users.Admin, h.conn.ID)
	if err != nil || len(repos) != 1 || repos[0].FullName != "acme/app" || repos[0].URL != "https://forgejo.test/acme/app" || repos[0].LastEventAt == nil {
		t.Fatalf("Repositories = %+v, %v", repos, err)
	}
	events, err := h.svc.Events(ctx, h.users.Admin, h.conn.ID, 50)
	if err != nil || len(events) != 2 || events[0].Status != "ignored" || events[0].Event != "issues" ||
		events[1].Status != "processed" || events[1].Repository == nil || *events[1].Repository != "acme/app" {
		t.Fatalf("Events = %+v, %v", events, err)
	}
	if one, _ := h.svc.Events(ctx, h.users.Admin, h.conn.ID, 1); len(one) != 1 {
		t.Fatalf("first 1 = %d", len(one))
	}
	if _, err := h.svc.Events(ctx, h.users.Member, h.conn.ID, 5); err == nil {
		t.Fatal("member read the events")
	}
}

// Forgejo 17 reports a run twice when it ends: as a workflow run with its real
// status and as a legacy action run (failure for a canceled run). The legacy
// report does not override the newer kind at the same time.
func TestLegacyRunReportDoesNotOverride(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.send(t, "push", push(repo1, "main", "c1", commitOf("c1", "ENG-1")))
	wf := func(status string) map[string]any {
		return map[string]any{"action": "run_completed", "run": map[string]any{
			"id": 7, "repository": repo1, "workflow_id": "ci.yml", "commit_sha": "c1", "status": status,
			"html_url": "https://forgejo.test/acme/app/actions/runs/7", "updated": t0,
		}}
	}
	legacy := ciRun(7, "ci.yml", "c1", "failure", t0)
	h.send(t, "workflow_run_cancelled", wf("cancelled"))
	h.send(t, "action_run_failure", legacy)
	if got := describe(h.development(t, i.ID)); fmt.Sprint(got) != fmt.Sprint([]string{"commit c1 ci:canceled"}) {
		t.Fatalf("after legacy report = %q", got)
	}
}
