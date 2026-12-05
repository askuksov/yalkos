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
