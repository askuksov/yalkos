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
