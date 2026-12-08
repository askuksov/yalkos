package gitlink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/githost"
	_ "github.com/askuksov/yalkos/internal/githost/bitbucket"
)

// sendBitbucket receives one signed Bitbucket delivery and applies what was queued.
func (h *hookEnv) sendBitbucket(t *testing.T, conn gitlink.Connection, secret, eventKey string, payload map[string]any) {
	t.Helper()
	h.n++
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{
		"X-Request-Uuid": {fmt.Sprint("bb-", h.n)}, "X-Event-Key": {eventKey},
		"X-Hub-Signature": {signed(secret, body)},
	}
	if res, err := h.svc.Receive(context.Background(), conn.ID, hdr, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("Receive = %v, %v", res, err)
	}
	h.applyQueued(t)
}

var bitbucketRepo = map[string]any{
	"uuid": "{r-1}", "full_name": "acme/app", "links": map[string]any{"html": map[string]any{"href": "https://bitbucket.test/acme/app"}},
}

// A pull request names its head by the 12 characters Bitbucket writes, the
// status of the build by the full hash: the stored branch gives the full one,
// so the build is found.
func TestBitbucketShortHeadSHAFindsCI(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	c, secret, err := h.svc.Create(ctx, h.users.Admin, gitlink.CreateInput{Name: "bb", Provider: gitlink.ProviderBitbucket})
	if err != nil {
		t.Fatal(err)
	}
	const full = "d3022fc0ca3d65c7f6654eea129d6bf0cf0ee08e"
	short := full[:12]
	h.sendBitbucket(t, c, secret, "repo:push", map[string]any{"repository": bitbucketRepo, "push": map[string]any{"changes": []any{
		map[string]any{"old": nil, "new": map[string]any{"type": "branch", "name": "eng-1-feat", "target": map[string]any{"hash": full}}},
	}}})
	h.sendBitbucket(t, c, secret, "pullrequest:created", map[string]any{"repository": bitbucketRepo, "pullrequest": map[string]any{
		"id": 5, "title": "Do it", "state": "OPEN", "updated_on": "2026-12-05T10:00:00+00:00",
		"source": map[string]any{"branch": map[string]any{"name": "eng-1-feat"}, "commit": map[string]any{"hash": short}},
		"links":  map[string]any{"html": map[string]any{"href": "https://bitbucket.test/acme/app/pull-requests/5"}},
	}})
	h.sendBitbucket(t, c, secret, "repo:commit_status_updated", map[string]any{"repository": bitbucketRepo, "commit_status": map[string]any{
		"name": "build", "state": "SUCCESSFUL", "key": "pipe", "url": "https://ci.test/1", "updated_on": "2026-12-05T10:05:00+00:00",
		"commit": map[string]any{"hash": full},
	}})
	// The external id of the run is made only by the Bitbucket parser.
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs WHERE external_id = $1 AND status = 'passed'`, full+":pipe"); n != 1 {
		t.Fatalf("runs from the status = %d, want 1", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests WHERE number = 5 AND head_sha = $1`, full); n != 1 {
		t.Fatal("pull request does not hold the full head sha")
	}
	var found bool
	for _, it := range h.development(t, i.ID) {
		if it.Kind == gitlink.ItemPullRequest && it.Number == 5 && it.CI != nil && it.CI.Status == githost.CIPassed {
			found = true
		}
	}
	if !found {
		t.Fatalf("pull request row has no passed CI: %q", describe(h.development(t, i.ID)))
	}
}

// A short head that is not the start of the stored branch's head, or a branch
// not stored at all, stays as the hosting wrote it; a full one is never changed.
func TestBitbucketShortHeadSHAKeptWhenUnknown(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	c, secret, err := h.svc.Create(ctx, h.users.Admin, gitlink.CreateInput{Name: "bb", Provider: gitlink.ProviderBitbucket})
	if err != nil {
		t.Fatal(err)
	}
	const full = "d3022fc0ca3d65c7f6654eea129d6bf0cf0ee08e"
	h.sendBitbucket(t, c, secret, "repo:push", map[string]any{"repository": bitbucketRepo, "push": map[string]any{"changes": []any{
		map[string]any{"old": nil, "new": map[string]any{"type": "branch", "name": "stored", "target": map[string]any{"hash": full}}},
	}}})
	pr := func(id int, branch, sha string) map[string]any {
		return map[string]any{"repository": bitbucketRepo, "pullrequest": map[string]any{
			"id": id, "title": "t", "state": "OPEN", "updated_on": "2026-12-05T10:00:00+00:00",
			"source": map[string]any{"branch": map[string]any{"name": branch}, "commit": map[string]any{"hash": sha}},
		}}
	}
	h.sendBitbucket(t, c, secret, "pullrequest:created", pr(1, "stored", "ffffffffffff"))       // another commit
	h.sendBitbucket(t, c, secret, "pullrequest:created", pr(2, "unknown", full[:12]))           // no such branch
	h.sendBitbucket(t, c, secret, "pullrequest:created", pr(3, "stored", full))                 // already full
	h.sendBitbucket(t, c, secret, "pullrequest:created", pr(4, "stored", "d3022fc0ca3dffffff")) // not a prefix
	for number, want := range map[int]string{1: "ffffffffffff", 2: full[:12], 3: full, 4: "d3022fc0ca3dffffff"} {
		if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests WHERE number = $1 AND head_sha = $2`, number, want); n != 1 {
			t.Errorf("pull request %d: head sha is not %q", number, want)
		}
	}
}

// Bitbucket sends the push and the pull request update in no fixed order:
// when the pull request comes first, the later push completes its short head.
func TestBitbucketShortHeadCompletedByLaterPush(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	c, secret, err := h.svc.Create(ctx, h.users.Admin, gitlink.CreateInput{Name: "bb", Provider: gitlink.ProviderBitbucket})
	if err != nil {
		t.Fatal(err)
	}
	const full = "d3022fc0ca3d65c7f6654eea129d6bf0cf0ee08e"
	h.sendBitbucket(t, c, secret, "pullrequest:created", map[string]any{"repository": bitbucketRepo, "pullrequest": map[string]any{
		"id": 5, "title": "Do it", "state": "OPEN", "updated_on": "2026-12-05T10:00:00+00:00",
		"source": map[string]any{"branch": map[string]any{"name": "eng-1-feat"}, "commit": map[string]any{"hash": full[:12]}},
		"links":  map[string]any{"html": map[string]any{"href": "https://bitbucket.test/acme/app/pull-requests/5"}},
	}})
	h.sendBitbucket(t, c, secret, "repo:push", map[string]any{"repository": bitbucketRepo, "push": map[string]any{"changes": []any{
		map[string]any{"old": nil, "new": map[string]any{"type": "branch", "name": "eng-1-feat", "target": map[string]any{"hash": full}}},
	}}})
	h.sendBitbucket(t, c, secret, "repo:commit_status_updated", map[string]any{"repository": bitbucketRepo, "commit_status": map[string]any{
		"name": "build", "state": "SUCCESSFUL", "key": "pipe", "url": "https://ci.test/1", "updated_on": "2026-12-05T10:05:00+00:00",
		"commit": map[string]any{"hash": full},
	}})
	if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests WHERE number = 5 AND head_sha = $1`, full); n != 1 {
		t.Fatal("pull request does not hold the full head sha")
	}
	var found bool
	for _, it := range h.development(t, i.ID) {
		if it.Kind == gitlink.ItemPullRequest && it.Number == 5 && it.CI != nil && it.CI.Status == githost.CIPassed {
			found = true
		}
	}
	if !found {
		t.Fatalf("pull request row has no passed CI: %q", describe(h.development(t, i.ID)))
	}
}

// A later pull request event can still name the old head by its 12 characters
// after the branch has moved on: the full head stored before is kept, and an
// event naming the new commit replaces it.
func TestBitbucketKeepsResolvedHeadOnLateEvent(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	c, secret, err := h.svc.Create(ctx, h.users.Admin, gitlink.CreateInput{Name: "bb", Provider: gitlink.ProviderBitbucket})
	if err != nil {
		t.Fatal(err)
	}
	const a = "d3022fc0ca3d65c7f6654eea129d6bf0cf0ee08e"
	const b = "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d"
	push := func(sha string) map[string]any {
		return map[string]any{"repository": bitbucketRepo, "push": map[string]any{"changes": []any{
			map[string]any{"old": nil, "new": map[string]any{"type": "branch", "name": "eng-1-feat", "target": map[string]any{"hash": sha}}},
		}}}
	}
	pr := func(at, sha string) map[string]any {
		return map[string]any{"repository": bitbucketRepo, "pullrequest": map[string]any{
			"id": 5, "title": "Do it", "state": "OPEN", "updated_on": at,
			"source": map[string]any{"branch": map[string]any{"name": "eng-1-feat"}, "commit": map[string]any{"hash": sha}},
		}}
	}
	head := func() string {
		var sha string
		if err := h.pool.QueryRow(ctx, `SELECT head_sha FROM git_pull_requests WHERE number = 5`).Scan(&sha); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	h.sendBitbucket(t, c, secret, "repo:push", push(a))
	h.sendBitbucket(t, c, secret, "pullrequest:created", pr("2026-12-05T10:00:00+00:00", a[:12]))
	h.sendBitbucket(t, c, secret, "repo:push", push(b))
	h.sendBitbucket(t, c, secret, "pullrequest:updated", pr("2026-12-05T10:10:00+00:00", a[:12]))
	if got := head(); got != a {
		t.Fatalf("after a late event head = %q, want the stored full %q", got, a)
	}
	h.sendBitbucket(t, c, secret, "pullrequest:updated", pr("2026-12-05T10:20:00+00:00", b[:12]))
	if got := head(); got != b {
		t.Fatalf("after an event for the new commit head = %q, want %q", got, b)
	}
}

func bbPush(branch, sha string) map[string]any {
	return map[string]any{"repository": bitbucketRepo, "push": map[string]any{"changes": []any{
		map[string]any{"old": nil, "new": map[string]any{"type": "branch", "name": branch, "target": map[string]any{"hash": sha}}},
	}}}
}

func bbPullRequest(number int, branch, sha string) map[string]any {
	return map[string]any{"repository": bitbucketRepo, "pullrequest": map[string]any{
		"id": number, "title": "t", "state": "OPEN", "updated_on": "2026-12-05T10:00:00+00:00",
		"source": map[string]any{"branch": map[string]any{"name": branch}, "commit": map[string]any{"hash": sha}},
	}}
}

// A head shorter than seven characters is no reliable start of a commit: a
// push whose head begins with it does not complete it, and a pull request
// event that comes after the push does not either.
func TestPullRequestHeadBelowMinimumNotCompleted(t *testing.T) {
	h := newHookEnv(t)
	c, secret, err := h.svc.Create(context.Background(), h.users.Admin, gitlink.CreateInput{Name: "bb", Provider: gitlink.ProviderBitbucket})
	if err != nil {
		t.Fatal(err)
	}
	const full = "abc12f0ca3d65c7f6654eea129d6bf0cf0ee08e1"
	h.sendBitbucket(t, c, secret, "pullrequest:created", bbPullRequest(1, "early", "abc12"))
	h.sendBitbucket(t, c, secret, "repo:push", bbPush("early", full))
	h.sendBitbucket(t, c, secret, "repo:push", bbPush("late", full))
	h.sendBitbucket(t, c, secret, "pullrequest:created", bbPullRequest(2, "late", "abc12"))
	for _, n := range []int{1, 2} {
		if got, _ := h.pullRequestHead(t, n); got != "abc12" {
			t.Errorf("pull request %d: head = %q, want abc12", n, got)
		}
	}
}

// A repository with SHA-256 object names has 64-character heads: they are as
// full as a SHA-1 head and complete an abbreviated one.
func TestPullRequestHeadCompletedBySHA256Push(t *testing.T) {
	h := newHookEnv(t)
	c, secret, err := h.svc.Create(context.Background(), h.users.Admin, gitlink.CreateInput{Name: "bb", Provider: gitlink.ProviderBitbucket})
	if err != nil {
		t.Fatal(err)
	}
	const full = "d3022fc0ca3d65c7f6654eea129d6bf0cf0ee08e1a2b3c4d5e6f708192a3b4c5"
	h.sendBitbucket(t, c, secret, "pullrequest:created", bbPullRequest(1, "early", full[:12]))
	h.sendBitbucket(t, c, secret, "repo:push", bbPush("early", full))
	h.sendBitbucket(t, c, secret, "repo:push", bbPush("late", full))
	h.sendBitbucket(t, c, secret, "pullrequest:created", bbPullRequest(2, "late", full[:12]))
	for _, n := range []int{1, 2} {
		if got, _ := h.pullRequestHead(t, n); got != full {
			t.Errorf("pull request %d: head = %q, want %q", n, got, full)
		}
	}
}
