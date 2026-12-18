package gitlink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/live/livetest"
)

// liveGitHub is a hook env whose service publishes live events, with a
// GitHub connection and a listener.
type liveGitHub struct {
	*hookEnv
	gh     gitlink.Connection
	secret string
	live   *livetest.Listener
}

func newLiveGitHub(t *testing.T) *liveGitHub {
	t.Helper()
	h := newHookEnv(t)
	h.svc.SetLive(live.NewPublisher(time.Now))
	c, secret, err := h.svc.Create(context.Background(), h.users.Admin, gitlink.CreateInput{Name: "gh", Provider: gitlink.ProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	return &liveGitHub{hookEnv: h, gh: c, secret: secret, live: livetest.Listen(t, h.pool)}
}

var ghRepo = map[string]any{"id": 77, "full_name": "acme/app", "html_url": "https://github.test/acme/app"}

const ghHead = "6113728f27ae82c7b1a177c8d03f9e96e0adf246"

func (g *liveGitHub) sendJSON(t *testing.T, event string, payload map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	g.sendGitHub(t, g.gh, g.secret, event, body)
}

// pr sends a GitHub pull request event of #5 from branch feature.
func (g *liveGitHub) pr(t *testing.T, action, title, body string, merged bool, at time.Time) {
	t.Helper()
	state := "open"
	if action == "closed" {
		state = "closed"
	}
	g.sendJSON(t, "pull_request", map[string]any{"action": action, "number": 5, "repository": ghRepo, "pull_request": map[string]any{
		"number": 5, "state": state, "title": title, "body": body, "html_url": "https://github.test/acme/app/pull/5",
		"merged": merged, "draft": false, "updated_at": at.Format(time.RFC3339),
		"head": map[string]any{"ref": "feature", "sha": ghHead},
	}})
}

var liveT0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

// gitEvents writes the events as "kind id issue milestone" and checks what
// every git event carries: the provider, no actor, no client, one project.
func gitEvents(t *testing.T, got []live.Event, project uuid.UUID) []string {
	t.Helper()
	out := make([]string, len(got))
	for n, e := range got {
		issueID, milestoneID := "-", "-"
		if e.IssueID != nil {
			issueID = e.IssueID.String()
		}
		if e.MilestoneID != nil {
			milestoneID = e.MilestoneID.String()
		}
		out[n] = fmt.Sprintf("%s %s %s %s", e.Kind, e.ID, issueID, milestoneID)
		if e.Action != "update" || e.Via != "github" || e.ActorID != nil || e.Client != "" || !slices.Equal(e.ProjectIDs, []uuid.UUID{project}) {
			t.Errorf("event %s: action %q via %q actor %v client %q projects %v", out[n], e.Action, e.Via, e.ActorID, e.Client, e.ProjectIDs)
		}
	}
	slices.Sort(out)
	return out
}

func issueEvent(i issue.Issue) string {
	return fmt.Sprintf("gitlink %s %s -", i.ID, i.ID)
}

func wantGit(t *testing.T, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

func TestGitPRMergeNotifiesIssue(t *testing.T) {
	g := newLiveGitHub(t)
	i := g.issue(t, "ENG")
	g.live.Take(t)

	g.pr(t, "opened", "ENG-1 fix the build", "", false, liveT0)
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), issueEvent(i))
	g.pr(t, "closed", "ENG-1 fix the build", "", true, liveT0.Add(time.Minute))
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), issueEvent(i))
}

func TestGitCIRunNotifiesIssue(t *testing.T) {
	g := newLiveGitHub(t)
	i := g.issue(t, "ENG")
	g.pr(t, "opened", "ENG-1 fix the build", "", false, liveT0)
	g.live.Take(t)

	g.sendJSON(t, "workflow_run", map[string]any{
		"action": "completed", "repository": ghRepo,
		"workflow_run": map[string]any{
			"id": 9, "name": "build", "head_sha": ghHead, "status": "completed", "conclusion": "success",
			"html_url": "https://github.test/acme/app/actions/runs/9", "updated_at": liveT0.Format(time.RFC3339),
		},
	})
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), issueEvent(i))

	// A run on a commit nothing links to concerns no issue.
	g.sendJSON(t, "workflow_run", map[string]any{
		"action": "completed", "repository": ghRepo,
		"workflow_run": map[string]any{
			"id": 10, "name": "build", "head_sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "status": "completed", "conclusion": "success",
			"html_url": "https://github.test/acme/app/actions/runs/10", "updated_at": liveT0.Format(time.RFC3339),
		},
	})
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID))
}

func TestGitRelinkNotifiesOldAndNewIssue(t *testing.T) {
	g := newLiveGitHub(t)
	first, second := g.issue(t, "ENG"), g.issue(t, "ENG")
	g.pr(t, "opened", "ENG-1 fix the build", "", false, liveT0)
	g.live.Take(t)

	// The title now names the second issue: both issues' links changed.
	g.pr(t, "edited", "ENG-2 fix the build", "", false, liveT0.Add(time.Minute))
	wantGit(t, gitEvents(t, g.live.Take(t), first.ProjectID), issueEvent(first), issueEvent(second))
}

func TestGitMilestoneLink(t *testing.T) {
	g := newLiveGitHub(t)
	ctx := context.Background()
	i := g.issue(t, "ENG")
	var milestoneID uuid.UUID
	if err := g.pool.QueryRow(ctx, `INSERT INTO milestones (project_id, name, sort_order, created_at, updated_at)
		VALUES ($1, 'm', 1, now(), now()) RETURNING id`, i.ProjectID).Scan(&milestoneID); err != nil {
		t.Fatal(err)
	}
	g.live.Take(t)

	g.pr(t, "opened", "Release", "For http://yalkos.test/p/ENG/milestones/"+milestoneID.String(), false, liveT0)
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), fmt.Sprintf("gitlink %s - %s", milestoneID, milestoneID))
}

func TestGitIgnoredEventSilent(t *testing.T) {
	g := newLiveGitHub(t)
	i := g.issue(t, "ENG")
	g.pr(t, "opened", "ENG-1 fix the build", "", false, liveT0)
	g.live.Take(t)

	g.pr(t, "labeled", "ENG-1 fix the build", "", false, liveT0.Add(time.Minute))
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID))
	if got := g.eventStatuses(t); got[len(got)-1] != "ignored pull request action labeled" {
		t.Fatalf("statuses = %q, want the last one ignored", got)
	}
}

// run sends a completed GitHub workflow run on sha.
func (g *liveGitHub) run(t *testing.T, id int, sha string) {
	t.Helper()
	g.sendJSON(t, "workflow_run", map[string]any{
		"action": "completed", "repository": ghRepo,
		"workflow_run": map[string]any{
			"id": id, "name": "build", "head_sha": sha, "status": "completed", "conclusion": "success",
			"html_url": fmt.Sprintf("https://github.test/acme/app/actions/runs/%d", id), "updated_at": liveT0.Format(time.RFC3339),
		},
	})
}

// push sends a GitHub push of branch with head after and commits sha → message.
func (g *liveGitHub) push(t *testing.T, branch, after string, commits ...[2]string) {
	t.Helper()
	cs := []any{}
	for _, c := range commits {
		cs = append(cs, map[string]any{
			"id": c[0], "message": c[1], "timestamp": liveT0.Format(time.RFC3339),
			"url": "https://github.test/acme/app/commit/" + c[0], "author": map[string]any{"name": "Ann", "username": "ann"},
		})
	}
	g.sendJSON(t, "push", map[string]any{
		"ref": "refs/heads/" + branch, "before": zeroSHA, "after": after, "deleted": after == zeroSHA,
		"commits": cs, "repository": ghRepo, "pusher": map[string]any{"name": "ann"},
	})
}

func TestGitCommentLinkNotifiesIssue(t *testing.T) {
	g := newLiveGitHub(t)
	ctx := context.Background()
	i := g.issue(t, "ENG")
	var commentID uuid.UUID
	if err := g.pool.QueryRow(ctx, `INSERT INTO comments (issue_id, author_id, body, created_at, updated_at)
		VALUES ($1, $2, 'c', now(), now()) RETURNING id`, i.ID, g.users.Admin.ID).Scan(&commentID); err != nil {
		t.Fatal(err)
	}
	g.live.Take(t)

	// The link is the comment's; the event is about the comment's issue.
	g.pr(t, "opened", "Answer", "See http://yalkos.test/issue/ENG-1#comment-"+commentID.String(), false, liveT0)
	wantLinks(t, g.links(t, "comment_id", commentID), "pr #5:pr_body")
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), issueEvent(i))
}

func TestGitBranchDeleteNotifiesIssue(t *testing.T) {
	g := newLiveGitHub(t)
	i := g.issue(t, "ENG")
	g.push(t, "eng-1-fix", ghHead)
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), issueEvent(i))

	g.push(t, "eng-1-fix", zeroSHA)
	if n := count(t, g.pool, `SELECT count(*) FROM git_branches WHERE deleted_at IS NOT NULL`); n != 1 {
		t.Fatalf("deleted branches = %d, want 1", n)
	}
	wantGit(t, gitEvents(t, g.live.Take(t), i.ProjectID), issueEvent(i))
}

// A CI run concerns the issues of the branches whose head it ran on and of
// the commit it ran on, and no others.
func TestGitCIRunOnBranchHeadAndCommit(t *testing.T) {
	g := newLiveGitHub(t)
	onBranch, onCommit := g.issue(t, "ENG"), g.issue(t, "ENG")
	const commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	g.push(t, "eng-1-fix", ghHead, [2]string{commit, "ENG-2 work"})
	wantGit(t, gitEvents(t, g.live.Take(t), onBranch.ProjectID), issueEvent(onBranch), issueEvent(onCommit))

	g.run(t, 21, ghHead)
	wantGit(t, gitEvents(t, g.live.Take(t), onBranch.ProjectID), issueEvent(onBranch))
	g.run(t, 22, commit)
	wantGit(t, gitEvents(t, g.live.Take(t), onBranch.ProjectID), issueEvent(onCommit))
}

func TestGitConnectionDeleteResets(t *testing.T) {
	g := newLiveGitHub(t)
	i := g.issue(t, "ENG")
	g.pr(t, "opened", "ENG-1 fix the build", "", false, liveT0)
	g.live.Take(t)

	if err := g.svc.Delete(context.Background(), g.users.Admin, g.gh.ID); err != nil {
		t.Fatal(err)
	}
	got := g.live.Take(t)
	if len(got) != 1 || got[0].Kind != live.KindReset {
		t.Fatalf("events = %+v, want one reset", got)
	}
	if n := count(t, g.pool, `SELECT count(*) FROM git_links WHERE issue_id = $1`, i.ID); n != 0 {
		t.Fatalf("links of the issue = %d, want none", n)
	}
}
