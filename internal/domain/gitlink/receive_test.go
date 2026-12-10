package gitlink_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	_ "github.com/askuksov/yalkos/internal/githost/forgejo"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

const zeroSHA = "0000000000000000000000000000000000000000"

// fakeQueue records queued event ids instead of running River.
type fakeQueue struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

func (f *fakeQueue) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, args.(gitlink.ApplyArgs).EventID)
	return &rivertype.JobInsertResult{}, nil
}

func (f *fakeQueue) take() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := f.ids
	f.ids = nil
	return ids
}

type hookEnv struct {
	env
	queue  *fakeQueue
	conn   gitlink.Connection
	secret string
	n      int
}

func newHookEnv(t *testing.T) *hookEnv {
	t.Helper()
	e := newEnv(t)
	q := &fakeQueue{}
	e.svc.SetQueue(q)
	c, secret := e.connection(t, "forgejo")
	return &hookEnv{env: e, queue: q, conn: c, secret: secret}
}

func signed(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// send receives one signed event on the connection and applies what was queued.
func (h *hookEnv) send(t *testing.T, eventType string, payload any) gitlink.ReceiveResult {
	t.Helper()
	return h.sendTo(t, h.conn.ID, h.secret, eventType, payload)
}

func (h *hookEnv) sendTo(t *testing.T, conn uuid.UUID, secret, eventType string, payload any) gitlink.ReceiveResult {
	t.Helper()
	h.n++
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{
		"X-Forgejo-Delivery": {fmt.Sprint("delivery-", h.n)}, "X-Forgejo-Event-Type": {eventType},
		"X-Hub-Signature-256": {signed(secret, body)},
	}
	res, err := h.svc.Receive(context.Background(), conn, hdr, body)
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	h.applyQueued(t)
	return res
}

func (h *hookEnv) applyQueued(t *testing.T) {
	t.Helper()
	for _, id := range h.queue.take() {
		if err := h.svc.ApplyNow(context.Background(), id); err != nil {
			t.Fatalf("ApplyNow: %v", err)
		}
	}
}

type repoJSON struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	HTMLURL  string `json:"html_url"`
}

var repo1 = repoJSON{ID: 1, FullName: "acme/app", HTMLURL: "https://forgejo.test/acme/app"}

type commitJSON struct {
	ID        string            `json:"id"`
	Message   string            `json:"message"`
	URL       string            `json:"url"`
	Timestamp time.Time         `json:"timestamp"`
	Author    map[string]string `json:"author"`
}

func commitOf(sha, msg string) commitJSON {
	return commitJSON{ID: sha, Message: msg, URL: "https://forgejo.test/acme/app/commit/" + sha,
		Timestamp: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Author: map[string]string{"name": "Ann"}}
}

func push(r repoJSON, branch, after string, commits ...commitJSON) map[string]any {
	return map[string]any{"ref": "refs/heads/" + branch, "before": zeroSHA, "after": after, "commits": commits, "repository": r}
}

func refEvent(r repoJSON, branch string) map[string]any {
	return map[string]any{"ref": branch, "ref_type": "branch", "sha": "abc", "repository": r}
}

func deleteEvent(r repoJSON, branch string) map[string]any {
	return map[string]any{"ref": branch, "ref_type": "branch", "pusher_type": "user", "repository": r}
}

type prOpts struct {
	action, title, body, head string
	merged                    bool
	updated                   time.Time
}

func pullRequest(r repoJSON, number int, o prOpts) map[string]any {
	if o.action == "" {
		o.action = "opened"
	}
	if o.updated.IsZero() {
		o.updated = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	}
	state := "open"
	if o.action == "closed" {
		state = "closed"
	}
	return map[string]any{"action": o.action, "number": number, "repository": r, "pull_request": map[string]any{
		"number": number, "state": state, "title": o.title, "body": o.body, "html_url": fmt.Sprintf("%s/pulls/%d", r.HTMLURL, number),
		"merged": o.merged, "draft": false, "updated_at": o.updated, "head": map[string]any{"ref": o.head, "sha": "headsha"},
	}}
}

// links lists "<object>:<source>" for every link of an issue, milestone or comment.
func (h *hookEnv) links(t *testing.T, column string, id uuid.UUID) []string {
	t.Helper()
	rows, err := h.pool.Query(context.Background(), `
		SELECT coalesce('branch '||b.name, 'commit '||c.sha, 'pr #'||p.number::text) || ':' || l.source
		FROM git_links l
		LEFT JOIN git_branches b ON b.id = l.branch_id
		LEFT JOIN git_commits c ON c.id = l.commit_id
		LEFT JOIN git_pull_requests p ON p.id = l.pull_request_id
		WHERE l.`+column+` = $1 ORDER BY 1`, id)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantLinks(t *testing.T, got []string, want ...string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("links = %q, want %q", got, want)
	}
}

func (h *hookEnv) eventStatuses(t *testing.T) []string {
	t.Helper()
	rows, err := h.pool.Query(context.Background(), `SELECT status || coalesce(' '||error, '') FROM git_events ORDER BY received_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReceiveVerifies(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	body := []byte(`{"ref":"refs/heads/x"}`)
	hdr := http.Header{"X-Forgejo-Delivery": {"d1"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed("wrong", body)}}
	if res, err := h.svc.Receive(ctx, h.conn.ID, hdr, body); err != nil || res != gitlink.Rejected {
		t.Fatalf("bad signature: %v, %v", res, err)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_events WHERE status = 'rejected' AND delivery_id IS NULL AND payload IS NULL`); n != 1 {
		t.Fatalf("rejected rows = %d", n)
	}
	if res, _ := h.svc.Receive(ctx, uuid.New(), hdr, body); res != gitlink.Unknown {
		t.Fatalf("unknown connection: %v", res)
	}
	off := false
	if _, err := h.svc.Update(ctx, h.users.Admin, h.conn.ID, gitlink.Patch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	hdr.Set("X-Hub-Signature-256", signed(h.secret, body))
	if res, _ := h.svc.Receive(ctx, h.conn.ID, hdr, body); res != gitlink.Unknown {
		t.Fatalf("disabled connection: %v", res)
	}
	on := true
	if _, err := h.svc.Update(ctx, h.users.Admin, h.conn.ID, gitlink.Patch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	hdr.Set("X-Forgejo-Event-Type", "issues")
	if res, _ := h.svc.Receive(ctx, h.conn.ID, hdr, body); res != gitlink.Ignored {
		t.Fatalf("unhandled type: %v", res)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_events`); n != 2 {
		t.Fatalf("events = %d, want 2 (rejected, ignored)", n)
	}
	if len(h.queue.take()) != 0 {
		t.Fatal("jobs queued for rejected or ignored events")
	}
	if c, _ := h.svc.Get(ctx, h.users.Admin, h.conn.ID); c.LastEventAt == nil {
		t.Fatal("last event time not set")
	}
}

func TestForgedDeliveryDoesNotBlockTheRealOne(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	body, _ := json.Marshal(push(repo1, "main", "abc"))
	forged := http.Header{"X-Forgejo-Delivery": {"real-id"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed("guess", body)}}
	if res, _ := h.svc.Receive(ctx, h.conn.ID, forged, body); res != gitlink.Rejected {
		t.Fatalf("forged: %v", res)
	}
	genuine := forged.Clone()
	genuine.Set("X-Hub-Signature-256", signed(h.secret, body))
	if res, err := h.svc.Receive(ctx, h.conn.ID, genuine, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("real: %v, %v", res, err)
	}
}

func TestReceiveDuplicate(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	body, _ := json.Marshal(push(repo1, "main", "abc"))
	hdr := http.Header{"X-Forgejo-Delivery": {"same"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(h.secret, body)}}
	for i, want := range []gitlink.ReceiveResult{gitlink.Accepted, gitlink.Duplicate} {
		if res, err := h.svc.Receive(ctx, h.conn.ID, hdr, body); err != nil || res != want {
			t.Fatalf("delivery %d: %v, %v", i, res, err)
		}
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_events`); n != 1 {
		t.Fatalf("events = %d", n)
	}
	if len(h.queue.take()) != 1 {
		t.Fatal("want one job")
	}
}

func TestPushLinksIssues(t *testing.T) {
	h := newHookEnv(t)
	eng := h.issue(t, "ENG")
	api := h.issue(t, "API")
	h.send(t, "push", push(repo1, "eng-1-fix", "c3",
		commitOf("c1", "Fix ENG-1\n\nbody"), commitOf("c2", "Retry the api-1 call"), commitOf("c3", "Tidy")))
	wantLinks(t, h.links(t, "issue_id", eng.ID), "branch eng-1-fix:branch", "commit c1:commit")
	wantLinks(t, h.links(t, "issue_id", api.ID))
	wantLinks(t, h.eventStatuses(t), "processed")
}

func TestNewBranchPushLinksOnlyCommitsThatMention(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	h.send(t, "push", push(repo1, "main", "old2", commitOf("old1", "Start ENG-1"), commitOf("old2", "Unrelated")))
	// A new branch carries older commits from main: none of them is linked
	// again, and only its own commit with the key is.
	h.send(t, "push", push(repo1, "eng-1-work", "new2", commitOf("old1", "Start ENG-1"), commitOf("old2", "Unrelated"),
		commitOf("new1", "Work"), commitOf("new2", "More ENG-1")))
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch eng-1-work:branch", "commit new2:commit", "commit old1:commit")
}

func TestPullRequestLinks(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	other := h.issue(t, "ENG")
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{title: "Do it", head: "eng-1-x", updated: t0}))
	wantLinks(t, h.links(t, "issue_id", i.ID), "pr #7:pr_branch")

	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "edited", title: "Do ENG-2", head: "eng-1-x", updated: t0.Add(time.Minute)}))
	wantLinks(t, h.links(t, "issue_id", other.ID), "pr #7:pr_title")
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "edited", title: "Do it", head: "eng-1-x", updated: t0.Add(2 * time.Minute)}))
	wantLinks(t, h.links(t, "issue_id", other.ID))

	var commentID, milestoneID uuid.UUID
	if err := h.pool.QueryRow(ctx, `INSERT INTO comments (issue_id, author_id, body, created_at, updated_at)
		VALUES ($1, $2, 'c', now(), now()) RETURNING id`, other.ID, h.users.Admin.ID).Scan(&commentID); err != nil {
		t.Fatal(err)
	}
	if err := h.pool.QueryRow(ctx, `INSERT INTO milestones (project_id, name, sort_order, created_at, updated_at)
		VALUES ($1, 'm', 1, now(), now()) RETURNING id`, other.ProjectID).Scan(&milestoneID); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("See http://yalkos.test/issue/ENG-2#comment-%s for http://yalkos.test/p/ENG/milestones/%s", commentID, milestoneID)
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "edited", title: "Do it", body: body, head: "eng-1-x", updated: t0.Add(3 * time.Minute)}))
	wantLinks(t, h.links(t, "comment_id", commentID), "pr #7:pr_body")
	wantLinks(t, h.links(t, "milestone_id", milestoneID), "pr #7:pr_body")
	wantLinks(t, h.links(t, "issue_id", other.ID))
	wantLinks(t, h.links(t, "issue_id", i.ID), "pr #7:pr_branch")
}

func TestStalePullRequestEventChangesNothing(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "closed", merged: true, title: "ENG-1", head: "x", updated: t0.Add(time.Hour)}))
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "edited", title: "Other", head: "x", updated: t0}))
	if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests WHERE state = 'merged' AND title = 'ENG-1'`); n != 1 {
		t.Fatal("stale event changed the pull request")
	}
	wantLinks(t, h.links(t, "issue_id", i.ID), "pr #7:pr_title")
}

func TestOldKeyResolves(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	p, err := h.projects.Get(ctx, "ENG")
	if err != nil {
		t.Fatal(err)
	}
	key := "CORE"
	if _, err := h.projects.Update(ctx, h.users.Admin, p.ID, projectKeyPatch(key)); err != nil {
		t.Fatal(err)
	}
	h.send(t, "push", push(repo1, "main", "c1", commitOf("c1", "Fix ENG-1")))
	wantLinks(t, h.links(t, "issue_id", i.ID), "commit c1:commit")
}

func TestConnectionsDoNotShareRepositories(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	c2, secret2 := h.connection(t, "second")
	h.send(t, "push", push(repo1, "eng-1-a", "c1"))
	h.sendTo(t, c2.ID, secret2, "push", push(repo1, "eng-1-b", "c1"))
	if n := count(t, h.pool, `SELECT count(*) FROM git_repositories`); n != 2 {
		t.Fatalf("repositories = %d, want one per connection", n)
	}
	if err := h.svc.Delete(ctx, h.users.Admin, c2.ID); err != nil {
		t.Fatal(err)
	}
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch eng-1-a:branch")
}

func TestBadPayloadFailsOnlyItsEvent(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	i := h.issue(t, "ENG")
	body := []byte(`{"ref": `)
	hdr := http.Header{"X-Forgejo-Delivery": {"bad"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(h.secret, body)}}
	if res, err := h.svc.Receive(ctx, h.conn.ID, hdr, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("broken JSON: %v, %v", res, err)
	}
	h.applyQueued(t)
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "assigned", title: "ENG-1", head: "x"}))
	h.send(t, "push", push(repo1, "eng-1-ok", "c1"))
	got := h.eventStatuses(t)
	if len(got) != 3 || got[0][:7] != "failed " || got[1] != "ignored pull request action assigned" || got[2] != "processed" {
		t.Fatalf("statuses = %q", got)
	}
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch eng-1-ok:branch")
}

func TestBranchDeleteAndCreate(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	h.send(t, "create", refEvent(repo1, "eng-1-new"))
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch eng-1-new:branch")
	h.send(t, "delete", deleteEvent(repo1, "eng-1-new"))
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE deleted_at IS NOT NULL`); n != 1 {
		t.Fatal("branch not marked deleted")
	}
}

// longBranchStored is the stored form of a branch name past 255 runes: the
// first 243 runes, "~" and 11 hex characters of the digest of the full name.
func longBranchStored(full string) string {
	sum := sha256.Sum256([]byte(full))
	return full[:243] + "~" + hex.EncodeToString(sum[:])[:11]
}

func TestLongBranchNameIsCapped(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	long := "eng-1-" + strings.Repeat("x", 294)
	stored := longBranchStored(long)
	if len([]rune(stored)) != 255 {
		t.Fatalf("stored name has %d runes, want 255", len([]rune(stored)))
	}
	h.send(t, "push", push(repo1, long, "c1"))
	var names []string
	rows, err := h.pool.Query(context.Background(), `SELECT name FROM git_branches`)
	if err != nil {
		t.Fatal(err)
	}
	if names, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != stored {
		t.Fatalf("branches = %q, want the name shortened to %q", names, stored)
	}
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch "+stored+":branch")

	// A mention past the cut is still found in the full name.
	late := strings.Repeat("y", 260) + "-eng-1"
	lateStored := longBranchStored(late)
	h.send(t, "create", refEvent(repo1, late))
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch "+stored+":branch", "branch "+lateStored+":branch")

	// The pull request of the long branch meets the same row.
	h.send(t, "pull_request", pullRequest(repo1, 3, prOpts{title: "Work", head: long}))
	if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests p JOIN git_branches b
		ON b.repository_id = p.repository_id AND b.name = p.head_branch WHERE p.number = 3 AND b.name = $1`, stored); n != 1 {
		t.Fatalf("pull request matches %d branches, want 1", n)
	}

	h.send(t, "delete", deleteEvent(repo1, long))
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = $1 AND deleted_at IS NOT NULL`, stored); n != 1 {
		t.Fatal("long branch not marked deleted")
	}
}

// Two names that differ only past the 255th rune stay two branches.
func TestLongBranchNamesStayApart(t *testing.T) {
	h := newHookEnv(t)
	i := h.issue(t, "ENG")
	shared := "feature/eng-1-" + strings.Repeat("z", 266)
	first, second := shared+"-one"+strings.Repeat("q", 16), shared+"-two"+strings.Repeat("q", 16)
	if len(first) != 300 || len(second) != 300 {
		t.Fatalf("branch lengths = %d and %d, want 300", len(first), len(second))
	}
	firstStored, secondStored := longBranchStored(first), longBranchStored(second)
	if firstStored == secondStored {
		t.Fatal("stored names are equal")
	}
	h.send(t, "push", push(repo1, first, "c1", commitOf("c1", "ENG-1 first")))
	h.send(t, "push", push(repo1, second, "c2", commitOf("c2", "ENG-1 second")))
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = ANY($1)`, []string{firstStored, secondStored}); n != 2 {
		t.Fatalf("%d branch rows, want 2", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_links l JOIN git_branches b ON b.id = l.branch_id WHERE l.issue_id = $1`, i.ID); n != 2 {
		t.Fatalf("%d branch links, want 2", n)
	}

	// The pull request of the second branch meets the second row only.
	h.send(t, "pull_request", pullRequest(repo1, 4, prOpts{title: "ENG-1 work", head: second}))
	if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests p JOIN git_branches b
		ON b.repository_id = p.repository_id AND b.name = p.head_branch WHERE p.number = 4 AND b.name = $1`, secondStored); n != 1 {
		t.Fatalf("pull request matches %d rows of the second branch, want 1", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_pull_requests p JOIN git_branches b
		ON b.repository_id = p.repository_id AND b.name = p.head_branch WHERE p.number = 4 AND b.name = $1`, firstStored); n != 0 {
		t.Fatalf("pull request matches %d rows of the first branch, want 0", n)
	}

	// Deleting one keeps the other.
	h.send(t, "delete", deleteEvent(repo1, first))
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = $1 AND deleted_at IS NOT NULL`, firstStored); n != 1 {
		t.Fatal("first branch not marked deleted")
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = $1 AND deleted_at IS NULL`, secondStored); n != 1 {
		t.Fatal("second branch was deleted with the first")
	}
}

func TestCIRunKeepsNewest(t *testing.T) {
	h := newHookEnv(t)
	run := func(action string, updated time.Time) map[string]any {
		return map[string]any{"action": action, "run": map[string]any{
			"id": 5, "repository": repo1, "workflow_id": "ci.yml", "commit_sha": "c1",
			"html_url": "https://forgejo.test/acme/app/actions/runs/1", "updated": updated,
		}}
	}
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	h.send(t, "action_run_success", run("success", t0.Add(time.Minute)))
	h.send(t, "action_run_failure", run("failure", t0))
	if n := count(t, h.pool, `SELECT count(*) FROM git_ci_runs WHERE status = 'passed'`); n != 1 {
		t.Fatal("older run report replaced the newer one")
	}
}

func TestReprocess(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	body := []byte(`{"ref": `)
	hdr := http.Header{"X-Forgejo-Delivery": {"bad"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(h.secret, body)}}
	if _, err := h.svc.Receive(ctx, h.conn.ID, hdr, body); err != nil {
		t.Fatal(err)
	}
	h.applyQueued(t)
	var id uuid.UUID
	if err := h.pool.QueryRow(ctx, `SELECT id FROM git_events`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Reprocess(ctx, h.users.Member, id); !errors.Is(err, kit.ErrForbidden) {
		t.Fatalf("member: %v", err)
	}
	if err := h.svc.Reprocess(ctx, h.users.Admin, id); err != nil {
		t.Fatal(err)
	}
	if ids := h.queue.take(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("queued = %v", ids)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_events WHERE status = 'pending' AND error IS NULL`); n != 1 {
		t.Fatal("event not pending again")
	}
	h.send(t, "push", push(repo1, "main", "c1"))
	var done uuid.UUID
	if err := h.pool.QueryRow(ctx, `SELECT id FROM git_events WHERE status = 'processed'`).Scan(&done); err != nil {
		t.Fatal(err)
	}
	wantInput(t, h.svc.Reprocess(ctx, h.users.Admin, done), "id", kit.ReasonNotAllowed)
	var nf kit.NotFoundError
	if err := h.svc.Reprocess(ctx, h.users.Admin, uuid.New()); !errors.As(err, &nf) {
		t.Fatalf("unknown event: %v", err)
	}
}

func TestCleanupKeepsSevenDays(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	for _, age := range []string{"8 days", "6 days"} {
		if _, err := h.pool.Exec(ctx, `INSERT INTO git_events (connection_id, event, status, received_at)
			VALUES ($1, 'push', 'processed', now() - $2::interval)`, h.conn.ID, age); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.pool.Exec(ctx, `INSERT INTO git_events (connection_id, event, status, received_at)
		VALUES ($1, 'push', 'pending', now() - interval '9 days')`, h.conn.ID); err != nil {
		t.Fatal(err)
	}
	n, err := h.svc.Cleanup(ctx, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("Cleanup = %d, %v", n, err)
	}
	if left := count(t, h.pool, `SELECT count(*) FROM git_events`); left != 2 {
		t.Fatalf("left = %d", left)
	}
}

func projectKeyPatch(key string) project.UpdateInput { return project.UpdateInput{Key: &key} }

// Forged requests cannot use up the budget of the genuine events, and only a
// few of them reach the event log.
func TestRejectedRequestsHaveTheirOwnBudget(t *testing.T) {
	pool, users, clock := testfx.New(t)
	q := &fakeQueue{}
	svc := gitlink.New(pool, gitlink.Options{Now: clock, BaseURL: "http://yalkos.test", Queue: q, EventsPerHour: 3, RejectedPerHour: 2})
	ctx := context.Background()
	c, secret, err := svc.Create(ctx, users.Admin, gitlink.CreateInput{Name: "f", Provider: gitlink.ProviderForgejo})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(push(repo1, "main", "abc"))
	for i := range 5 {
		hdr := http.Header{"X-Forgejo-Delivery": {fmt.Sprint("f", i)}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed("guess", body)}}
		if res, err := svc.Receive(ctx, c.ID, hdr, body); err != nil || res != gitlink.Rejected {
			t.Fatalf("forged %d: %v, %v", i, res, err)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'rejected'`); n != 2 {
		t.Fatalf("rejected rows = %d, want 2", n)
	}
	for i, want := range []gitlink.ReceiveResult{gitlink.Accepted, gitlink.Accepted, gitlink.Accepted, gitlink.Limited} {
		hdr := http.Header{"X-Forgejo-Delivery": {fmt.Sprint("g", i)}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(secret, body)}}
		if res, err := svc.Receive(ctx, c.ID, hdr, body); err != nil || res != want {
			t.Fatalf("genuine %d: %v, %v, want %v", i, res, err, want)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'pending'`); n != 3 {
		t.Fatalf("pending rows = %d, want 3", n)
	}
}

// A run cut short (timeout, stop) still marks its event failed, so it can be
// processed again instead of staying pending.
func TestCanceledRunMarksTheEventFailed(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	body, _ := json.Marshal(push(repo1, "main", "c1"))
	hdr := http.Header{"X-Forgejo-Delivery": {"d"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(h.secret, body)}}
	if _, err := h.svc.Receive(ctx, h.conn.ID, hdr, body); err != nil {
		t.Fatal(err)
	}
	ids := h.queue.take()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_ = h.svc.ApplyNow(canceled, ids[0])
	got := h.eventStatuses(t)
	if len(got) != 1 || !strings.HasPrefix(got[0], "failed ") {
		t.Fatalf("statuses = %q", got)
	}
}

// A pending event whose job is gone (crash, discarded job) is failed as
// interrupted; one with a live job is left alone.
func TestRecoverInterrupted(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	var lost, queued uuid.UUID
	for _, id := range []*uuid.UUID{&lost, &queued} {
		if err := h.pool.QueryRow(ctx, `INSERT INTO git_events (connection_id, event, status, payload, received_at)
			VALUES ($1, 'push', 'pending', '{}', now()) RETURNING id`, h.conn.ID).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.pool.Exec(ctx, `INSERT INTO river_job (args, kind, max_attempts, queue, state)
		VALUES (jsonb_build_object('eventId', $1::text), 'git_event', 1, 'git', 'available')`, queued); err != nil {
		t.Fatal(err)
	}
	n, err := h.svc.RecoverInterrupted(ctx)
	if err != nil || n != 1 {
		t.Fatalf("RecoverInterrupted = %d, %v", n, err)
	}
	var st, msg string
	if err := h.pool.QueryRow(ctx, `SELECT status, coalesce(error, '') FROM git_events WHERE id = $1`, lost).Scan(&st, &msg); err != nil || st != "failed" || msg == "" {
		t.Fatalf("lost event = %s %q %v", st, msg, err)
	}
	if err := h.pool.QueryRow(ctx, `SELECT status FROM git_events WHERE id = $1`, queued).Scan(&st); err != nil || st != "pending" {
		t.Fatalf("queued event = %s %v", st, err)
	}
	if err := h.svc.Reprocess(ctx, h.users.Admin, lost); err != nil {
		t.Fatalf("Reprocess after recovery: %v", err)
	}
}

func TestAccepting(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	if ok, err := h.svc.Accepting(ctx, h.conn.ID); err != nil || !ok {
		t.Fatalf("enabled: %v %v", ok, err)
	}
	if ok, _ := h.svc.Accepting(ctx, uuid.New()); ok {
		t.Fatal("unknown connection accepted")
	}
	off := false
	if _, err := h.svc.Update(ctx, h.users.Admin, h.conn.ID, gitlink.Patch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := h.svc.Accepting(ctx, h.conn.ID); ok {
		t.Fatal("disabled connection accepted")
	}
}

// An event that is not used keeps the reason in the event log.
func TestIgnoredEventKeepsReason(t *testing.T) {
	h := newHookEnv(t)
	tag := push(repo1, "main", "abc")
	tag["ref"] = "refs/tags/v1"
	h.send(t, "pull_request", pullRequest(repo1, 7, prOpts{action: "assigned"}))
	h.send(t, "push", tag)
	if res := h.send(t, "issues", map[string]any{"repository": repo1}); res != gitlink.Ignored {
		t.Fatalf("unhandled type: %v", res)
	}
	want := []string{"ignored pull request action assigned", "ignored tag push", "ignored event type not handled"}
	if got := h.eventStatuses(t); !slices.Equal(got, want) {
		t.Fatalf("statuses = %q, want %q", got, want)
	}
}

// A connection over its hourly budget gets one note per hour in the event log;
// the other dropped events leave nothing.
func TestLimitedEventLoggedOncePerHour(t *testing.T) {
	pool, users, _ := testfx.New(t)
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	svc := gitlink.New(pool, gitlink.Options{Now: func() time.Time { return now }, BaseURL: "http://yalkos.test", Queue: &fakeQueue{}, EventsPerHour: 2})
	ctx := context.Background()
	c, secret, err := svc.Create(ctx, users.Admin, gitlink.CreateInput{Name: "f", Provider: gitlink.ProviderForgejo})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	receive := func(want gitlink.ReceiveResult) {
		t.Helper()
		n++
		body, _ := json.Marshal(push(repo1, "main", "abc"))
		hdr := http.Header{"X-Forgejo-Delivery": {fmt.Sprint("d", n)}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(secret, body)}}
		if res, err := svc.Receive(ctx, c.ID, hdr, body); err != nil || res != want {
			t.Fatalf("event %d: %v, %v, want %v", n, res, err, want)
		}
	}
	limited := func(want int) {
		t.Helper()
		got := count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'limited' AND delivery_id IS NULL AND payload IS NULL
			AND error = 'over the hourly limit; some events were dropped'`)
		if got != want {
			t.Fatalf("limited rows = %d, want %d", got, want)
		}
	}
	for _, want := range []gitlink.ReceiveResult{gitlink.Accepted, gitlink.Accepted, gitlink.Limited, gitlink.Limited} {
		receive(want)
	}
	limited(1)
	now = now.Add(2 * time.Hour)
	for _, want := range []gitlink.ReceiveResult{gitlink.Accepted, gitlink.Accepted, gitlink.Limited, gitlink.Limited} {
		receive(want)
	}
	limited(2)
	if got := count(t, pool, `SELECT count(*) FROM git_events`); got != 6 {
		t.Fatalf("events = %d, want 6 (4 accepted, 2 notes)", got)
	}
}

// Deleting a connection while one of its events is processed must not
// deadlock: both lock the connection before the event.
func TestDeleteWhileProcessingDoesNotDeadlock(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	for round := range 20 {
		c, secret := h.connection(t, fmt.Sprint("round-", round))
		body, _ := json.Marshal(push(repo1, "main", "abc", commitOf("c1", "work")))
		hdr := http.Header{"X-Forgejo-Delivery": {"d"}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(secret, body)}}
		if res, err := h.svc.Receive(ctx, c.ID, hdr, body); err != nil || res != gitlink.Accepted {
			t.Fatalf("round %d: receive: %v, %v", round, res, err)
		}
		id := h.queue.take()[0]
		errs := make(chan error, 2)
		start := make(chan struct{})
		go func() { <-start; errs <- h.svc.ApplyOnce(ctx, id) }()
		go func() { <-start; errs <- h.svc.Delete(ctx, h.users.Admin, c.ID) }()
		close(start)
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}
}

// The lock apply takes on the connection keeps the connection from being
// deleted but lets the requests of the connection go on (they touch it).
func TestEventLockAllowsTouchAndBlocksDelete(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	h.send(t, "push", push(repo1, "main", "abc"))
	var eventID uuid.UUID
	if err := h.pool.QueryRow(ctx, `SELECT id FROM git_events WHERE connection_id = $1`, h.conn.ID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	holder, err := h.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := q.New(holder).LockGitConnectionOfEvent(ctx, eventID); err != nil {
		t.Fatal(err)
	}
	// try runs sql in a second transaction that gives up when the row is locked.
	try := func(sql string) error {
		tx, err := h.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, sql, h.conn.ID)
		return err
	}
	if err := try(`UPDATE git_connections SET last_event_at = now() WHERE id = $1`); err != nil {
		t.Errorf("touch while the connection is locked: %v", err)
	}
	var pe *pgconn.PgError
	if err := try(`DELETE FROM git_connections WHERE id = $1`); !errors.As(err, &pe) || pe.Code != "55P03" {
		t.Errorf("delete while the connection is locked: err = %v, want lock_not_available", err)
	}
}

// GitHub pings (sent when a webhook is created or tested) do not use the
// hourly event budget: they are logged as ignored and never queued.
func TestPingSkipsEventBudget(t *testing.T) {
	pool, users, clock := testfx.New(t)
	queue := &fakeQueue{}
	svc := gitlink.New(pool, gitlink.Options{Now: clock, BaseURL: "http://yalkos.test", Queue: queue, EventsPerHour: 1})
	ctx := context.Background()
	c, secret, err := svc.Create(ctx, users.Admin, gitlink.CreateInput{Name: "gh", Provider: gitlink.ProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	receive := func(delivery, eventType string, body []byte) gitlink.ReceiveResult {
		t.Helper()
		hdr := http.Header{"X-Github-Delivery": {delivery}, "X-Github-Event": {eventType}, "X-Hub-Signature-256": {signed(secret, body)}}
		res, err := svc.Receive(ctx, c.ID, hdr, body)
		if err != nil {
			t.Fatalf("Receive %s: %v", delivery, err)
		}
		return res
	}
	ping := []byte(`{"zen":"Keep it logically awesome.","hook_id":1}`)
	for i := range 3 {
		if res := receive(fmt.Sprint("ping-", i), "ping", ping); res != gitlink.Ignored {
			t.Fatalf("ping %d: %v, want Ignored", i, res)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'ignored' AND error = 'ping'
		AND delivery_id LIKE 'ping-%' AND payload IS NULL`); n != 3 {
		t.Fatalf("ignored ping rows = %d, want 3", n)
	}
	if ids := queue.take(); len(ids) != 0 {
		t.Fatalf("pings queued: %v", ids)
	}
	// A verified ping touches the connection.
	if n := count(t, pool, `SELECT count(*) FROM git_connections WHERE id = $1 AND last_event_at IS NOT NULL`, c.ID); n != 1 {
		t.Fatal("last_event_at not set after a verified ping")
	}
	// The same delivery id is a duplicate.
	if res := receive("ping-0", "ping", ping); res != gitlink.Duplicate {
		t.Fatalf("repeated ping: %v, want Duplicate", res)
	}
	// A badly signed ping is rejected and leaves no ignored row.
	badHdr := http.Header{"X-Github-Delivery": {"ping-bad"}, "X-Github-Event": {"ping"}, "X-Hub-Signature-256": {"sha256=00"}}
	if res, err := svc.Receive(ctx, c.ID, badHdr, ping); err != nil || res != gitlink.Rejected {
		t.Fatalf("badly signed ping: %v, %v, want Rejected", res, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'ignored' AND error = 'ping'`); n != 3 {
		t.Fatalf("ignored ping rows after a rejected ping = %d, want 3", n)
	}
	if res := receive("push-1", "push", []byte(`{"ref":"refs/heads/main"}`)); res != gitlink.Accepted {
		t.Fatalf("push after pings: %v, want Accepted", res)
	}
}

// Verified pings have their own hourly budget: over it they are dropped without
// a trace, and the events budget stays untouched.
func TestPingsHaveTheirOwnLimit(t *testing.T) {
	pool, users, clock := testfx.New(t)
	queue := &fakeQueue{}
	svc := gitlink.New(pool, gitlink.Options{Now: clock, BaseURL: "http://yalkos.test", Queue: queue, EventsPerHour: 1, PingsPerHour: 2})
	ctx := context.Background()
	c, secret, err := svc.Create(ctx, users.Admin, gitlink.CreateInput{Name: "gh", Provider: gitlink.ProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	receive := func(delivery, eventType string, body []byte) gitlink.ReceiveResult {
		t.Helper()
		hdr := http.Header{"X-Github-Delivery": {delivery}, "X-Github-Event": {eventType}, "X-Hub-Signature-256": {signed(secret, body)}}
		res, err := svc.Receive(ctx, c.ID, hdr, body)
		if err != nil {
			t.Fatalf("Receive %s: %v", delivery, err)
		}
		return res
	}
	ping := []byte(`{"zen":"Keep it logically awesome.","hook_id":1}`)
	for i, want := range []gitlink.ReceiveResult{gitlink.Ignored, gitlink.Ignored, gitlink.Limited} {
		if res := receive(fmt.Sprint("ping-", i), "ping", ping); res != want {
			t.Fatalf("ping %d: %v, want %v", i, res, want)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'ignored' AND error = 'ping'`); n != 2 {
		t.Fatalf("ignored ping rows = %d, want 2", n)
	}
	// A dropped ping leaves no row at all, not even the hourly note.
	if n := count(t, pool, `SELECT count(*) FROM git_events WHERE connection_id = $1`, c.ID); n != 2 {
		t.Fatalf("event rows = %d, want 2", n)
	}
	if res := receive("push-1", "push", []byte(`{"ref":"refs/heads/main"}`)); res != gitlink.Accepted {
		t.Fatalf("push after pings: %v, want Accepted", res)
	}
}

// The note on a connection over its budget is written once per hour; when the
// transaction that writes it does not commit, the next dropped event writes it.
func TestLimitedNoteRefundedOnRollback(t *testing.T) {
	pool, users, _ := testfx.New(t)
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	svc := gitlink.New(pool, gitlink.Options{Now: func() time.Time { return now }, BaseURL: "http://yalkos.test", Queue: &fakeQueue{}, EventsPerHour: 1})
	ctx := context.Background()
	c, secret, err := svc.Create(ctx, users.Admin, gitlink.CreateInput{Name: "f", Provider: gitlink.ProviderForgejo})
	if err != nil {
		t.Fatal(err)
	}
	// The first insert of a note fails; a sequence is not rolled back with the
	// transaction, so the failure happens once.
	if _, err := pool.Exec(ctx, `
		CREATE SEQUENCE fail_limited_seq;
		CREATE FUNCTION fail_limited_once() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('fail_limited_seq') = 1 THEN
				RAISE EXCEPTION 'injected failure';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_limited_once BEFORE INSERT ON git_events
			FOR EACH ROW WHEN (NEW.status = 'limited') EXECUTE FUNCTION fail_limited_once();`); err != nil {
		t.Fatal(err)
	}
	n := 0
	receive := func() (gitlink.ReceiveResult, error) {
		n++
		body, _ := json.Marshal(push(repo1, "main", "abc"))
		hdr := http.Header{"X-Forgejo-Delivery": {fmt.Sprint("d", n)}, "X-Forgejo-Event-Type": {"push"}, "X-Hub-Signature-256": {signed(secret, body)}}
		return svc.Receive(ctx, c.ID, hdr, body)
	}
	limited := func() int {
		t.Helper()
		return count(t, pool, `SELECT count(*) FROM git_events WHERE status = 'limited'`)
	}
	if res, err := receive(); err != nil || res != gitlink.Accepted {
		t.Fatalf("first event: %v, %v", res, err)
	}
	if _, err := receive(); err == nil {
		t.Fatal("note insert did not fail")
	}
	if got := limited(); got != 0 {
		t.Fatalf("limited rows after the failure = %d, want 0", got)
	}
	if res, err := receive(); err != nil || res != gitlink.Limited {
		t.Fatalf("event after the failure: %v, %v, want Limited", res, err)
	}
	if got := limited(); got != 1 {
		t.Fatalf("limited rows = %d, want 1 (the note of the hour)", got)
	}
	if res, err := receive(); err != nil || res != gitlink.Limited {
		t.Fatalf("next event: %v, %v, want Limited", res, err)
	}
	if got := limited(); got != 1 {
		t.Fatalf("limited rows = %d, want still 1", got)
	}
}
