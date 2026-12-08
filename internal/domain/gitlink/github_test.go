package gitlink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/githost"
	_ "github.com/askuksov/yalkos/internal/githost/github"
)

// githubStatus is a recorded GitHub status payload with its update time moved.
func githubStatus(t *testing.T, file string, updated time.Time) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "githost", "github", "testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p["updated_at"] = updated.Format(time.RFC3339)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// sendGitHub receives one signed GitHub delivery and applies what was queued.
func (h *hookEnv) sendGitHub(t *testing.T, conn gitlink.Connection, secret, eventType string, body []byte) {
	t.Helper()
	h.n++
	hdr := http.Header{
		"X-Github-Delivery": {fmt.Sprint("gh-", h.n)}, "X-Github-Event": {eventType},
		"X-Hub-Signature-256": {signed(secret, body)},
	}
	if res, err := h.svc.Receive(context.Background(), conn.ID, hdr, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("Receive = %v, %v", res, err)
	}
	h.applyQueued(t)
}

// Statuses of one commit and context are one run: the newest state wins,
// whatever order they arrive in.
func TestGitHubStatusSameContextOneRun(t *testing.T) {
	h := newHookEnv(t)
	c, secret, err := h.svc.Create(context.Background(), h.users.Admin, gitlink.CreateInput{Name: "gh", Provider: gitlink.ProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.sendGitHub(t, c, secret, "status", githubStatus(t, "status_pending.json", t0))
	h.sendGitHub(t, c, secret, "status", githubStatus(t, "status_success.json", t0.Add(time.Minute)))
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs`); n != 1 {
		t.Fatalf("runs = %d, want 1", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs WHERE status = 'passed' AND name = 'default'`); n != 1 {
		t.Fatal("run is not passed")
	}
	// A late report of the older pending state changes nothing.
	h.sendGitHub(t, c, secret, "status", githubStatus(t, "status_pending.json", t0))
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs WHERE status = 'passed'`); n != 1 {
		t.Fatal("older status replaced the newer one")
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_events WHERE connection_id = $1 AND status = 'processed'`, c.ID); n != 3 {
		t.Fatalf("processed events = %d, want 3", n)
	}
}

// A commit status and a workflow run may share a name: they are two reports
// of the commit, and a later status replaces only the earlier status.
func TestCommitStatusAndWorkflowRunApart(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	c, secret, err := h.svc.Create(ctx, h.users.Admin, gitlink.CreateInput{Name: "gh", Provider: gitlink.ProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	const sha = "6113728f27ae82c7b1a177c8d03f9e96e0adf246"
	repo := map[string]any{"id": 77, "full_name": "acme/app", "html_url": "https://github.test/acme/app"}
	send := func(event string, payload map[string]any) {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		h.sendGitHub(t, c, secret, event, body)
	}
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	send("push", map[string]any{
		"ref": "refs/heads/main", "before": "0000000000000000000000000000000000000000", "after": sha,
		"commits": []any{map[string]any{
			"id": sha, "message": "ENG-1 work", "timestamp": t0.Format(time.RFC3339),
			"url": "https://github.test/acme/app/commit/" + sha, "author": map[string]any{"name": "Ann", "username": "ann"},
		}},
		"repository": repo, "pusher": map[string]any{"name": "ann"},
	})
	status := func(state string, at time.Time) map[string]any {
		return map[string]any{
			"sha": sha, "context": "build", "state": state, "updated_at": at.Format(time.RFC3339),
			"target_url": nil, "repository": repo,
		}
	}
	send("status", status("failure", t0))
	send("workflow_run", map[string]any{
		"action": "completed", "repository": repo,
		"workflow_run": map[string]any{
			"id": 9, "name": "build", "head_sha": sha, "status": "completed", "conclusion": "success",
			"html_url": "https://github.test/acme/app/actions/runs/9", "updated_at": t0.Format(time.RFC3339),
		},
	})
	ci := func() *gitlink.CISummary {
		t.Helper()
		for _, it := range h.development(t, i.ID) {
			if it.Kind == gitlink.ItemCommit && it.SHA == sha {
				return it.CI
			}
		}
		t.Fatalf("commit %s is not in %q", sha, describe(h.development(t, i.ID)))
		return nil
	}
	got := ci()
	if got == nil || len(got.Runs) != 2 || got.Status != githost.CIFailed {
		t.Fatalf("ci = %+v, want 2 runs and failed", got)
	}
	send("status", status("success", t0.Add(time.Minute)))
	got = ci()
	if got == nil || len(got.Runs) != 2 || got.Status != githost.CIPassed {
		t.Fatalf("ci after the second status = %+v, want 2 runs and passed", got)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs WHERE kind = 'status'`); n != 1 {
		t.Fatalf("status rows = %d, want 1", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs WHERE kind = 'run'`); n != 1 {
		t.Fatalf("run rows = %d, want 1", n)
	}
}
