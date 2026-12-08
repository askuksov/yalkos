package github_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/githost"
	_ "github.com/askuksov/yalkos/internal/githost/github"
)

func provider(t *testing.T) githost.Provider {
	t.Helper()
	p, ok := githost.Lookup("github")
	if !ok {
		t.Fatal("github provider not registered")
	}
	return p
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func parse(t *testing.T, eventType, file string) githost.Event {
	t.Helper()
	evs, err := provider(t).Parse(eventType, fixture(t, file))
	if err != nil {
		t.Fatalf("Parse %s: %v", file, err)
	}
	if len(evs) != 1 {
		t.Fatalf("Parse %s: %d events, want 1", file, len(evs))
	}
	return evs[0]
}

func at(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

var (
	helloWorld = githost.Repo{ExternalID: "186853002", FullName: "Codertocat/Hello-World", URL: "https://github.com/Codertocat/Hello-World"}
	octoRepo   = githost.Repo{ExternalID: "300029405", FullName: "octo-org/octo-repo", URL: "https://github.com/octo-org/octo-repo"}
)

const (
	pushSHA = "6113728f27ae82c7b1a177c8d03f9e96e0adf246"
	prSHA   = "ec26c3e57ca3a959ca5aad62de7213c562f8c821"
	runSHA  = "3484a3fb816e0859fd6e1cea078d76385ff50625"
)

// sameRun compares runs, the times by instant (a payload offset is not UTC).
func sameRun(t *testing.T, file string, got, want githost.CIRun) {
	t.Helper()
	if !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("%s: updated at %v, want %v", file, got.UpdatedAt, want.UpdatedAt)
	}
	got.UpdatedAt, want.UpdatedAt = time.Time{}, time.Time{}
	if got != want {
		t.Errorf("%s: run = %+v, want %+v", file, got, want)
	}
}

func TestVerify(t *testing.T) {
	p := provider(t)
	body := []byte(`{"a":1}`)
	good := sign("s3cret", body)
	cases := map[string]struct {
		header http.Header
		want   bool
	}{
		"right secret":   {http.Header{"X-Hub-Signature-256": {"sha256=" + good}}, true},
		"wrong secret":   {http.Header{"X-Hub-Signature-256": {"sha256=" + sign("other", body)}}, false},
		"missing header": {http.Header{}, false},
		"sha1 only":      {http.Header{"X-Hub-Signature": {"sha1=" + good[:40]}}, false},
		"no prefix":      {http.Header{"X-Hub-Signature-256": {good}}, false},
		"odd hex":        {http.Header{"X-Hub-Signature-256": {"sha256=" + good[:63]}}, false},
	}
	for name, c := range cases {
		if got := p.Verify("s3cret", c.header, body); got != c.want {
			t.Errorf("%s: Verify = %v, want %v", name, got, c.want)
		}
	}
	if p.Verify("", http.Header{"X-Hub-Signature-256": {"sha256=" + sign("", body)}}, body) {
		t.Error("empty secret verified")
	}
}

func TestHeaders(t *testing.T) {
	p := provider(t)
	h := http.Header{"X-Github-Delivery": {"d-1"}, "X-Github-Event": {"pull_request"}}
	if p.DeliveryID(h) != "d-1" || p.EventType(h) != "pull_request" {
		t.Fatalf("DeliveryID = %q, EventType = %q", p.DeliveryID(h), p.EventType(h))
	}
	for _, e := range []string{"push", "pull_request", "workflow_run", "status"} {
		if !p.Handles(e) {
			t.Errorf("Handles(%q) = false", e)
		}
	}
	// A push already says whether a branch was created or deleted and carries
	// its head, so create and delete add nothing. A ping is logged by Receive
	// without being queued (see IsPing).
	for _, e := range []string{"create", "delete", "issues", "check_suite", "workflow_job", "ping", ""} {
		if p.Handles(e) {
			t.Errorf("Handles(%q) = true", e)
		}
	}
}

func TestIsPing(t *testing.T) {
	p, ok := provider(t).(githost.Pinger)
	if !ok {
		t.Fatal("github provider is not a githost.Pinger")
	}
	if !p.IsPing("ping") {
		t.Error(`IsPing("ping") = false`)
	}
	for _, e := range []string{"push", "Ping", ""} {
		if p.IsPing(e) {
			t.Errorf("IsPing(%q) = true", e)
		}
	}
}

func TestParsePush(t *testing.T) {
	for _, file := range []string{"push.json", "push_new_branch.json", "push_no_username.json"} {
		ev := parse(t, "push", file)
		if ev.Kind != githost.KindPush || ev.Repo != helloWorld || ev.Branch != "master" || ev.HeadSHA != pushSHA {
			t.Fatalf("%s: event = %+v", file, ev)
		}
		if len(ev.Commits) != 1 {
			t.Fatalf("%s: commits = %d", file, len(ev.Commits))
		}
		want := githost.Commit{
			SHA: pushSHA, Message: "Initial commit", Author: "Codertocat", At: at("2019-05-15T15:19:25Z"),
			URL: "https://github.com/Codertocat/Hello-World/commit/" + pushSHA,
		}
		if c := ev.Commits[0]; c != want {
			t.Fatalf("%s: commit = %+v, want %+v", file, c, want)
		}
	}
}

func TestParsePushDeleteAndTag(t *testing.T) {
	ev := parse(t, "push", "push_delete.json")
	if ev.Kind != githost.KindBranchDelete || ev.Branch != "old" || ev.Repo != helloWorld || len(ev.Commits) != 0 {
		t.Fatalf("delete = %+v", ev)
	}
	// A tag push (here the deletion of a tag) has no effect.
	_, err := provider(t).Parse("push", fixture(t, "push_tag.json"))
	if !errors.Is(err, githost.ErrIgnored) || err.Error() != "tag push" {
		t.Fatalf("tag: err = %v", err)
	}
}

func TestParsePullRequest(t *testing.T) {
	const opened, changed = "2019-05-15T15:20:33Z", "2019-05-15T15:21:18Z"
	for file, want := range map[string]struct {
		state   githost.PRState
		updated string
	}{
		"pr_opened.json": {githost.PROpen, opened}, "pr_edited.json": {githost.PROpen, opened},
		"pr_synchronize.json": {githost.PROpen, opened}, "pr_reopened.json": {githost.PROpen, opened},
		"pr_ready.json": {githost.PROpen, changed}, "pr_draft.json": {githost.PRDraft, changed},
		"pr_merged.json": {githost.PRMerged, changed}, "pr_closed.json": {githost.PRClosed, changed},
		// The state comes from the body: a merged pull request that is edited stays merged.
		"pr_edited_after_merge.json": {githost.PRMerged, changed},
	} {
		ev := parse(t, "pull_request", file)
		pr := ev.PR
		if ev.Kind != githost.KindPullRequest || ev.Repo != helloWorld || pr == nil {
			t.Fatalf("%s: event = %+v", file, ev)
		}
		wantPR := githost.PullRequest{
			Number: 2, Title: "Update the README with new information.", Body: "This is a pretty simple change that we need to pull into master.",
			HeadBranch: "changes", HeadSHA: prSHA, URL: "https://github.com/Codertocat/Hello-World/pull/2",
			State: want.state, UpdatedAt: at(want.updated),
		}
		if *pr != wantPR {
			t.Fatalf("%s: pr = %+v, want %+v", file, *pr, wantPR)
		}
	}
	for _, c := range []struct{ file, want string }{
		{"pr_labeled.json", "pull request action labeled"},
		{"pr_assigned.json", "pull request action assigned"},
	} {
		_, err := provider(t).Parse("pull_request", fixture(t, c.file))
		if !errors.Is(err, githost.ErrIgnored) || err.Error() != c.want {
			t.Errorf("%s: err = %v, want ignored with %q", c.file, err, c.want)
		}
	}
}

// withPR returns a pull request fixture with the given fields of pull_request replaced.
func withPR(t *testing.T, file string, fields map[string]any) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, file), &doc); err != nil {
		t.Fatal(err)
	}
	pr := doc["pull_request"].(map[string]any)
	for k, v := range fields {
		pr[k] = v
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The action only decides whether the event is read; the state is the one of
// the pull request in the body.
func TestParsePullRequestStateFromBody(t *testing.T) {
	for name, c := range map[string]struct {
		file   string
		fields map[string]any
		want   githost.PRState
	}{
		"closed action, open body":    {"pr_closed.json", map[string]any{"state": "open"}, githost.PROpen},
		"closed action, draft body":   {"pr_closed.json", map[string]any{"state": "open", "draft": true}, githost.PRDraft},
		"opened action, closed body":  {"pr_opened.json", map[string]any{"state": "closed"}, githost.PRClosed},
		"opened action, merged body":  {"pr_opened.json", map[string]any{"state": "closed", "merged": true}, githost.PRMerged},
		"edited action, merged body":  {"pr_edited.json", map[string]any{"state": "closed", "merged": true}, githost.PRMerged},
		"draft flag on a closed body": {"pr_opened.json", map[string]any{"state": "closed", "draft": true}, githost.PRClosed},
	} {
		evs, err := provider(t).Parse("pull_request", withPR(t, c.file, c.fields))
		if err != nil || len(evs) != 1 || evs[0].PR == nil || evs[0].PR.State != c.want {
			t.Errorf("%s: evs = %+v, err = %v, want %s", name, evs, err, c.want)
		}
	}
	_, err := provider(t).Parse("pull_request", withPR(t, "pr_opened.json", map[string]any{"state": "locked"}))
	if !errors.Is(err, githost.ErrIgnored) || err.Error() != "pull request state locked" {
		t.Errorf("unknown state: err = %v, want ignored with %q", err, "pull request state locked")
	}
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, "pr_opened.json"), &doc); err != nil {
		t.Fatal(err)
	}
	doc["action"] = ""
	noAction, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider(t).Parse("pull_request", noAction)
	if !errors.Is(err, githost.ErrIgnored) || err.Error() != "pull request without action" {
		t.Errorf("no action: err = %v, want ignored with %q", err, "pull request without action")
	}
	_, err = provider(t).Parse("pull_request", withPR(t, "pr_opened.json", map[string]any{"state": nil}))
	if !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("no state: err = %v, want ErrIgnored", err)
	}
}

func TestParseWorkflowRun(t *testing.T) {
	const requested, finished = "2020-10-05T16:33:24Z", "2020-10-05T16:33:49Z"
	for file, want := range map[string]struct {
		status  githost.CIStatus
		updated string
	}{
		"workflow_run_requested.json": {githost.CIQueued, requested}, "workflow_run_in_progress.json": {githost.CIRunning, requested},
		"workflow_run_success.json": {githost.CIPassed, finished}, "workflow_run_success_with_pull_requests.json": {githost.CIPassed, finished},
		"workflow_run_failure.json": {githost.CIFailed, finished}, "workflow_run_action_required.json": {githost.CIQueued, requested},
	} {
		ev := parse(t, "workflow_run", file)
		if ev.Kind != githost.KindCIRun || ev.Repo != octoRepo || ev.Run == nil {
			t.Fatalf("%s: event = %+v", file, ev)
		}
		wantRun := githost.CIRun{
			ExternalID: "289782451", Name: "test", CommitSHA: runSHA, URL: "https://github.com/octo-org/octo-repo/actions/runs/289782451",
			Status: want.status, UpdatedAt: at(want.updated),
		}
		sameRun(t, file, *ev.Run, wantRun)
		if ev.Run.Kind == githost.CIKindStatus {
			t.Errorf("%s: a workflow run has kind %q", file, ev.Run.Kind)
		}
	}
}

// A run without a name takes the name of its workflow; with neither it is
// called "Workflow".
func TestWorkflowRunName(t *testing.T) {
	run := func(name, workflow string) []byte {
		return []byte(`{"action":"completed","workflow_run":{"id":1,"name":"` + name + `","head_sha":"abc","html_url":"u","status":"completed",` +
			`"conclusion":"success","updated_at":"2026-12-03T10:00:00Z"},"workflow":{"name":"` + workflow + `"},` +
			`"repository":{"id":1,"full_name":"a/b","html_url":"https://github.com/a/b"}}`)
	}
	for _, c := range []struct{ name, workflow, want string }{
		{"ci", "other", "ci"}, {"", "build", "build"}, {"", "", "Workflow"},
	} {
		evs, err := provider(t).Parse("workflow_run", run(c.name, c.workflow))
		if err != nil || len(evs) != 1 || evs[0].Run.Name != c.want {
			t.Errorf("name %q, workflow %q: evs = %+v, err = %v, want name %q", c.name, c.workflow, evs, err, c.want)
		}
	}
}

func TestWorkflowRunStatusMapping(t *testing.T) {
	run := func(status, conclusion string) []byte {
		c := "null"
		if conclusion != "" {
			c = `"` + conclusion + `"`
		}
		return []byte(`{"action":"x","workflow_run":{"id":1,"name":"ci","head_sha":"abc","html_url":"u","status":"` + status +
			`","conclusion":` + c + `,"updated_at":"2026-12-03T10:00:00Z"},"repository":{"id":1,"full_name":"a/b","html_url":"https://github.com/a/b"}}`)
	}
	for _, c := range []struct {
		status, conclusion string
		want               githost.CIStatus
	}{
		{"queued", "", githost.CIQueued}, {"requested", "", githost.CIQueued}, {"waiting", "", githost.CIQueued}, {"pending", "", githost.CIQueued},
		{"in_progress", "", githost.CIRunning},
		{"completed", "success", githost.CIPassed},
		{"completed", "failure", githost.CIFailed}, {"completed", "timed_out", githost.CIFailed}, {"completed", "startup_failure", githost.CIFailed},
		{"completed", "cancelled", githost.CICanceled},
		{"completed", "skipped", githost.CISkipped}, {"completed", "neutral", githost.CISkipped},
		{"completed", "action_required", githost.CIQueued}, {"completed", "stale", githost.CIQueued},
	} {
		evs, err := provider(t).Parse("workflow_run", run(c.status, c.conclusion))
		if err != nil || len(evs) != 1 || evs[0].Run.Status != c.want {
			t.Errorf("%s/%s: evs = %+v, err = %v, want %s", c.status, c.conclusion, evs, err, c.want)
		}
	}
	for _, c := range []struct{ status, conclusion string }{{"completed", ""}, {"completed", "whatever"}, {"strange", ""}} {
		_, err := provider(t).Parse("workflow_run", run(c.status, c.conclusion))
		if !errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s/%s: err = %v, want ErrIgnored", c.status, c.conclusion, err)
		}
	}
}

func TestParseStatus(t *testing.T) {
	for file, want := range map[string]githost.CIStatus{"status_success.json": githost.CIPassed, "status_pending.json": githost.CIRunning} {
		ev := parse(t, "status", file)
		if ev.Kind != githost.KindCIRun || ev.Repo != helloWorld || ev.Run == nil {
			t.Fatalf("%s: event = %+v", file, ev)
		}
		wantRun := githost.CIRun{
			ExternalID: "status:" + pushSHA + ":default", Name: "default", CommitSHA: pushSHA,
			URL:    "https://github.com/Codertocat/Hello-World/commit/" + pushSHA, // target_url is null
			Status: want, UpdatedAt: at("2019-05-15T15:20:55Z"), Kind: githost.CIKindStatus,
		}
		sameRun(t, file, *ev.Run, wantRun)
	}
	status := func(state, target string) []byte {
		return []byte(`{"sha":"abc","state":"` + state + `","context":"ci/x","target_url":` + target +
			`,"updated_at":"2026-12-03T10:00:00Z","repository":{"id":1,"full_name":"a/b","html_url":"https://github.com/a/b"}}`)
	}
	for state, want := range map[string]githost.CIStatus{"pending": githost.CIRunning, "success": githost.CIPassed, "failure": githost.CIFailed, "error": githost.CIFailed} {
		evs, err := provider(t).Parse("status", status(state, `"https://ci.test/run/1"`))
		if err != nil || len(evs) != 1 || evs[0].Run.Status != want || evs[0].Run.URL != "https://ci.test/run/1" {
			t.Errorf("%s: evs = %+v, err = %v", state, evs, err)
		}
	}
	if _, err := provider(t).Parse("status", status("strange", "null")); !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("unknown state: err = %v, want ErrIgnored", err)
	}
	// An empty target_url falls back to the commit page as well.
	evs, err := provider(t).Parse("status", status("success", `""`))
	if err != nil || evs[0].Run.URL != "https://github.com/a/b/commit/abc" {
		t.Errorf("empty target_url: evs = %+v, err = %v", evs, err)
	}
}

func TestParseBrokenJSON(t *testing.T) {
	p := provider(t)
	for _, e := range []string{"push", "pull_request", "workflow_run", "status"} {
		_, err := p.Parse(e, []byte(`{"ref": `))
		if err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s: err = %v, want a parse error", e, err)
		}
	}
	if _, err := p.Parse("push", []byte(`{"ref": "refs/heads/x", "after": "abc"}`)); err == nil || errors.Is(err, githost.ErrIgnored) {
		t.Errorf("push without repository: err = %v", err)
	}
}

func TestParseUnhandled(t *testing.T) {
	_, err := provider(t).Parse("issues", fixture(t, "push.json"))
	if !errors.Is(err, githost.ErrIgnored) || err.Error() != githost.ReasonEventNotHandled {
		t.Fatalf("err = %v", err)
	}
}

// A ping queued before pings were logged on receipt still reads as "Ignored -
// ping" instead of a generic reason.
func TestParsePing(t *testing.T) {
	_, err := provider(t).Parse("ping", []byte(`{"zen":"Keep it logically awesome.","hook_id":1}`))
	if !errors.Is(err, githost.ErrIgnored) || err.Error() != "ping" {
		t.Fatalf("err = %v, want ignored with ping", err)
	}
}

// A webhook set to application/x-www-form-urlencoded wraps the JSON in a
// payload field.
func TestParseFormEncodedBody(t *testing.T) {
	for _, e := range []string{"push", "pull_request", "workflow_run", "status"} {
		_, err := provider(t).Parse(e, []byte("payload=%7B%22ref%22%3A%22refs%2Fheads%2Fmain%22%7D"))
		if err == nil || errors.Is(err, githost.ErrIgnored) || err.Error() != "content type must be application/json" {
			t.Errorf("%s: err = %v, want the content type error", e, err)
		}
	}
}

// Only the name of a commit author is kept, never an address.
func TestParsePushAuthorNames(t *testing.T) {
	push := func(author string) []byte {
		return []byte(`{"ref":"refs/heads/main","after":"abc","deleted":false,"repository":{"id":1,"full_name":"a/b","html_url":"https://github.com/a/b"},` +
			`"commits":[{"id":"abc","message":"m","url":"u","timestamp":"2026-12-03T10:00:00Z","author":` + author + `}]}`)
	}
	for name, c := range map[string]struct{ author, want string }{
		"name":                  {`{"name":"Ann","username":"ann"}`, "Ann"},
		"name with address":     {`{"name":"Ann <ann@x.io>","username":"ann"}`, "Ann"},
		"address as name":       {`{"name":"ann@x.io","username":"ann"}`, "ann"},
		"address, no username":  {`{"name":"ann@x.io"}`, ""},
		"address twice":         {`{"name":"ann@x.io <ann@x.io>","username":"ann"}`, "ann"},
		"no name":               {`{"username":"ann"}`, "ann"},
		"no author":             {`null`, ""},
		"address, empty fields": {`{"name":"ann@x.io","username":""}`, ""},
	} {
		evs, err := provider(t).Parse("push", push(c.author))
		if err != nil || len(evs) != 1 || len(evs[0].Commits) != 1 {
			t.Fatalf("%s: evs = %+v, err = %v", name, evs, err)
		}
		if got := evs[0].Commits[0].Author; got != c.want {
			t.Errorf("%s: author = %q, want %q", name, got, c.want)
		}
	}
}

func TestBranchURL(t *testing.T) {
	p := provider(t)
	for branch, want := range map[string]string{
		"main":          "https://github.com/acme/app/tree/main",
		"feature/yal-6": "https://github.com/acme/app/tree/feature/yal-6",
		"feature/a b":   "https://github.com/acme/app/tree/feature/a%20b",
		"a b#c?":        "https://github.com/acme/app/tree/a%20b%23c%3F",
	} {
		if got := p.BranchURL("https://github.com/acme/app", branch); got != want {
			t.Errorf("BranchURL(%q) = %q, want %q", branch, got, want)
		}
	}
	if got := p.BranchURL("https://github.com/acme/app/", "main"); got != "https://github.com/acme/app/tree/main" {
		t.Errorf("trailing slash: %q", got)
	}
}

// The event header is not signed: a signed body sent under another event type
// must not change its meaning.
func TestGitHubHeaderMismatch(t *testing.T) {
	p := provider(t)
	for _, c := range []struct{ eventType, file string }{
		{"push", "pr_opened.json"},
		{"push", "workflow_run_success.json"},
		{"push", "status_success.json"},
		{"pull_request", "push.json"},
		{"pull_request", "status_success.json"},
		{"pull_request", "workflow_run_success.json"},
		{"workflow_run", "push.json"},
		{"workflow_run", "pr_opened.json"},
		{"workflow_run", "status_success.json"},
		{"status", "push.json"},
		{"status", "pr_opened.json"},
		{"status", "workflow_run_success.json"},
	} {
		_, err := p.Parse(c.eventType, fixture(t, c.file))
		if err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s as %s: err = %v, want a mismatch error", c.file, c.eventType, err)
			continue
		}
		if err.Error() != "event type does not match the payload" {
			t.Errorf("%s as %s: err = %q", c.file, c.eventType, err)
		}
	}
}
