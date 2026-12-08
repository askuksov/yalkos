package gitlink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	_ "github.com/askuksov/yalkos/internal/githost/gitlab"
)

// sendGitLabPipeline receives one pipeline delivery of pipeline 7 and applies it.
func (h *hookEnv) sendGitLabPipeline(t *testing.T, conn gitlink.Connection, secret, status, createdAt, finishedAt, url string) {
	t.Helper()
	h.n++
	attrs := map[string]any{
		"id": 7, "name": "build", "sha": "bcbb5ec396a2c0f828686f14fac9b80b780504f2",
		"status": status, "created_at": createdAt, "url": url,
	}
	if finishedAt != "" {
		attrs["finished_at"] = finishedAt
	}
	body, err := json.Marshal(map[string]any{
		"object_kind": "pipeline", "object_attributes": attrs,
		"project": map[string]any{"id": 1, "web_url": "https://gitlab.test/acme/app", "path_with_namespace": "acme/app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{
		"X-Gitlab-Event": {"Pipeline Hook"}, "X-Gitlab-Token": {secret},
		"Idempotency-Key": {fmt.Sprint("gl-", h.n)},
	}
	if res, err := h.svc.Receive(context.Background(), conn.ID, hdr, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("Receive = %v, %v", res, err)
	}
	h.applyQueued(t)
}

func (h *hookEnv) gitlabConnection(t *testing.T) (gitlink.Connection, string) {
	t.Helper()
	c, secret, err := h.svc.Create(context.Background(), h.users.Admin, gitlink.CreateInput{Name: "gl", Provider: gitlink.ProviderGitLab})
	if err != nil {
		t.Fatal(err)
	}
	return c, secret
}

func (h *hookEnv) runStatus(t *testing.T) (status, url string) {
	t.Helper()
	if err := h.pool.QueryRow(context.Background(), `SELECT status, url FROM git_ci_runs`).Scan(&status, &url); err != nil {
		t.Fatal(err)
	}
	return status, url
}

// GitLab writes pending after running with the same created_at: the pipeline
// stays running, and a finished report of a later time still replaces it.
func TestGitLabPipelineKeepsLaterStatusOnTie(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.gitlabConnection(t)
	const at = "2026-12-08T10:00:00Z"
	const url = "https://gitlab.test/acme/app/-/pipelines/7"
	h.sendGitLabPipeline(t, c, secret, "running", at, "", url)
	h.sendGitLabPipeline(t, c, secret, "pending", at, "", url)
	if s, _ := h.runStatus(t); s != "running" {
		t.Fatalf("status after pending = %q, want running", s)
	}
	h.sendGitLabPipeline(t, c, secret, "success", at, "2026-12-08T10:00:01Z", url)
	if s, _ := h.runStatus(t); s != "passed" {
		t.Fatalf("status after success = %q, want passed", s)
	}
}

// A report of the same moment never takes a finished run back to running, and
// a report of equal rank is replaced by the later delivery.
func TestCIFinalStatusKeptOnTie(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.gitlabConnection(t)
	const at = "2026-12-08T10:00:00Z"
	h.sendGitLabPipeline(t, c, secret, "success", at, at, "https://gitlab.test/p/1")
	h.sendGitLabPipeline(t, c, secret, "running", at, "", "https://gitlab.test/p/2")
	if s, u := h.runStatus(t); s != "passed" || u != "https://gitlab.test/p/1" {
		t.Fatalf("run = %q %q, want passed with the first url", s, u)
	}

	h = newHookEnv(t)
	c, secret = h.gitlabConnection(t)
	h.sendGitLabPipeline(t, c, secret, "running", at, "", "https://gitlab.test/p/1")
	h.sendGitLabPipeline(t, c, secret, "running", at, "", "https://gitlab.test/p/2")
	if s, u := h.runStatus(t); s != "running" || u != "https://gitlab.test/p/2" {
		t.Fatalf("run = %q %q, want running with the later url", s, u)
	}
}

// sendGitLab receives one GitLab delivery of an event type and applies it.
func (h *hookEnv) sendGitLab(t *testing.T, conn gitlink.Connection, secret, eventType string, payload map[string]any) {
	t.Helper()
	h.n++
	payload["project"] = map[string]any{"id": 1, "web_url": "https://gitlab.test/acme/app", "path_with_namespace": "acme/app"}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{
		"X-Gitlab-Event": {eventType}, "X-Gitlab-Token": {secret},
		"Idempotency-Key": {fmt.Sprint("gl-", h.n)},
	}
	if res, err := h.svc.Receive(context.Background(), conn.ID, hdr, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("Receive = %v, %v", res, err)
	}
	h.applyQueued(t)
}

// glMergeRequest is a merge request delivery; a nil lastCommit is a null one.
func glMergeRequest(state, action, updatedAt string, lastCommit any) map[string]any {
	return map[string]any{"object_kind": "merge_request", "object_attributes": map[string]any{
		"iid": 3, "title": "Do it", "state": state, "action": action, "source_branch": "eng-1-feat",
		"url": "https://gitlab.test/acme/app/-/merge_requests/3", "updated_at": updatedAt, "last_commit": lastCommit,
	}}
}

func glPush(branch, sha string) map[string]any {
	return map[string]any{"object_kind": "push", "ref": "refs/heads/" + branch, "after": sha}
}

func (h *hookEnv) pullRequestHead(t *testing.T, number int) (head, state string) {
	t.Helper()
	if err := h.pool.QueryRow(context.Background(), `SELECT head_sha, state FROM git_pull_requests WHERE number = $1`, number).Scan(&head, &state); err != nil {
		t.Fatal(err)
	}
	return head, state
}

// Closing or merging a merge request whose webhook has no last commit is
// applied: the state changes and the stored head stays.
func TestGitLabMergeRequestWithoutLastCommitKeepsHead(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.gitlabConnection(t)
	const head = "e59094b8de0f2f91abbe4760a52d9137260252d8"
	h.sendGitLab(t, c, secret, "Merge Request Hook", glMergeRequest("opened", "open", "2026-12-08T10:00:00Z", map[string]any{"id": head}))
	h.sendGitLab(t, c, secret, "Merge Request Hook", glMergeRequest("closed", "close", "2026-12-08T10:05:00Z", nil))
	if got, state := h.pullRequestHead(t, 3); got != head || state != "closed" {
		t.Fatalf("head, state = %q, %q, want %q, closed", got, state, head)
	}
	h.sendGitLab(t, c, secret, "Merge Request Hook", glMergeRequest("merged", "merge", "2026-12-08T10:10:00Z", map[string]any{}))
	if got, state := h.pullRequestHead(t, 3); got != head || state != "merged" {
		t.Fatalf("head, state = %q, %q, want %q, merged", got, state, head)
	}
}

// A head that is empty is not the start of any commit: a push never fills it.
func TestEmptyPullRequestHeadNotCompletedByPush(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.gitlabConnection(t)
	h.sendGitLab(t, c, secret, "Merge Request Hook", glMergeRequest("opened", "open", "2026-12-08T10:00:00Z", nil))
	h.sendGitLab(t, c, secret, "Push Hook", glPush("eng-1-feat", "e59094b8de0f2f91abbe4760a52d9137260252d8"))
	if got, _ := h.pullRequestHead(t, 3); got != "" {
		t.Fatalf("head = %q, want empty", got)
	}
}
