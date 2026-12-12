package gitlab_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/githost"
	_ "github.com/askuksov/yalkos/internal/githost/gitlab"
)

func provider(t *testing.T) githost.Provider {
	t.Helper()
	p, ok := githost.Lookup("gitlab")
	if !ok {
		t.Fatal("gitlab provider not registered")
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
	diaspora = githost.Repo{ExternalID: "15", FullName: "mike/diaspora", URL: "http://example.com/mike/diaspora"}
	flight   = githost.Repo{ExternalID: "2", FullName: "flightjs/flight-management", URL: "http://gitlab.example.com/flightjs/flight-management"}
	glTest   = githost.Repo{ExternalID: "1", FullName: "gitlab-org/gitlab-test", URL: "http://192.168.64.1:3005/gitlab-org/gitlab-test"}
)

const (
	pushSHA     = "da1560886d4f094c3e6c9ef40349f7d38b5d27d7"
	mrSHA       = "e59094b8de0f2f91abbe4760a52d9137260252d8"
	pipelineSHA = "bcbb5ec396a2c0f828686f14fac9b80b780504f2"
	mrBase      = "http://gitlab.example.com/flightjs/flight-management"
)

func TestVerify(t *testing.T) {
	p := provider(t)
	body := []byte(`{"a":1}`)
	cases := map[string]struct {
		secret string
		header http.Header
		want   bool
	}{
		"right token":    {"s3cret", http.Header{"X-Gitlab-Token": {"s3cret"}}, true},
		"wrong token":    {"s3cret", http.Header{"X-Gitlab-Token": {"other"}}, false},
		"prefix of it":   {"s3cret", http.Header{"X-Gitlab-Token": {"s3cre"}}, false},
		"longer token":   {"s3cret", http.Header{"X-Gitlab-Token": {"s3cret2"}}, false},
		"missing header": {"s3cret", http.Header{}, false},
		"empty header":   {"s3cret", http.Header{"X-Gitlab-Token": {""}}, false},
		"empty secret":   {"", http.Header{"X-Gitlab-Token": {""}}, false},
		"signature only": {"s3cret", http.Header{"Webhook-Signature": {"v1,abc"}}, false},
	}
	for name, c := range cases {
		if got := p.Verify(c.secret, c.header, body); got != c.want {
			t.Errorf("%s: Verify = %v, want %v", name, got, c.want)
		}
	}
}

func TestHeaders(t *testing.T) {
	p := provider(t)
	h := http.Header{"Idempotency-Key": {"i-1"}, "Webhook-Id": {"w-1"}, "X-Gitlab-Event-Uuid": {"u-1"}, "X-Gitlab-Event": {"Merge Request Hook"}}
	if p.DeliveryID(h) != "i-1" || p.EventType(h) != "Merge Request Hook" {
		t.Fatalf("DeliveryID = %q, EventType = %q", p.DeliveryID(h), p.EventType(h))
	}
	if got := p.DeliveryID(http.Header{"Webhook-Id": {"w-1"}, "X-Gitlab-Event-Uuid": {"u-1"}}); got != "w-1" {
		t.Errorf("DeliveryID without Idempotency-Key = %q, want w-1", got)
	}
	if got := p.DeliveryID(http.Header{"X-Gitlab-Event-Uuid": {"u-1"}}); got != "u-1" {
		t.Errorf("DeliveryID with the event UUID only = %q, want u-1", got)
	}
	if got := p.DeliveryID(http.Header{}); got != "" {
		t.Errorf("DeliveryID without headers = %q", got)
	}
	for _, e := range []string{"Push Hook", "Merge Request Hook", "Pipeline Hook"} {
		if !p.Handles(e) {
			t.Errorf("Handles(%q) = false", e)
		}
	}
	for _, e := range []string{"Tag Push Hook", "Note Hook", "Issue Hook", "Job Hook", "System Hook", "push", ""} {
		if p.Handles(e) {
			t.Errorf("Handles(%q) = true", e)
		}
	}
}

func TestParse(t *testing.T) {
	const updated = "2026-01-16T05:56:25Z"
	wantMR := func(state githost.PRState, updated string) *githost.PullRequest {
		return &githost.PullRequest{
			Number: 16, Title: "Add input validation to booking form", Body: "This merge request adds input validation to the booking form.",
			HeadBranch: "feature/booking-validation", HeadSHA: mrSHA, URL: mrBase + "/-/merge_requests/16",
			State: state, UpdatedAt: at(updated),
		}
	}
	wantRun := func(status githost.CIStatus, updated string) *githost.CIRun {
		return &githost.CIRun{
			ExternalID: "31", Name: "Pipeline for branch: master", CommitSHA: pipelineSHA,
			URL: "http://example.com/gitlab-org/gitlab-test/-/pipelines/31", Status: status, UpdatedAt: at(updated),
		}
	}
	const created, finished = "2016-08-12T15:23:28Z", "2016-08-12T15:26:29Z"
	cases := []struct {
		eventType, file string
		kind            githost.Kind
		repo            githost.Repo
		branch, head    string
		pr              *githost.PullRequest
		run             *githost.CIRun
	}{
		{"Push Hook", "push.json", githost.KindPush, diaspora, "master", pushSHA, nil, nil},
		{"Push Hook", "push_delete.json", githost.KindBranchDelete, diaspora, "master", "", nil, nil},
		{"Merge Request Hook", "mr_open.json", githost.KindPullRequest, flight, "", "", wantMR(githost.PROpen, updated), nil},
		{"Merge Request Hook", "mr_update.json", githost.KindPullRequest, flight, "", "", wantMR(githost.PROpen, updated), nil},
		{"Merge Request Hook", "mr_update_push.json", githost.KindPullRequest, flight, "", "", wantMR(githost.PROpen, updated), nil},
		{"Merge Request Hook", "mr_draft.json", githost.KindPullRequest, flight, "", "", wantMR(githost.PRDraft, updated), nil},
		{"Merge Request Hook", "mr_merged.json", githost.KindPullRequest, flight, "", "", wantMR(githost.PRMerged, updated), nil},
		{"Merge Request Hook", "mr_closed.json", githost.KindPullRequest, flight, "", "", wantMR(githost.PRClosed, updated), nil},
		{"Pipeline Hook", "pipeline_success.json", githost.KindCIRun, glTest, "", "", nil, wantRun(githost.CIPassed, finished)},
		{"Pipeline Hook", "pipeline_failed.json", githost.KindCIRun, glTest, "", "", nil, wantRun(githost.CIFailed, finished)},
		{"Pipeline Hook", "pipeline_running.json", githost.KindCIRun, glTest, "", "", nil, wantRun(githost.CIRunning, created)},
	}
	for _, c := range cases {
		ev := parse(t, c.eventType, c.file)
		if ev.Kind != c.kind || ev.Repo != c.repo || ev.Branch != c.branch || ev.HeadSHA != c.head {
			t.Errorf("%s: event = %+v", c.file, ev)
			continue
		}
		switch {
		case c.pr != nil:
			if ev.PR == nil || !ev.PR.UpdatedAt.Equal(c.pr.UpdatedAt) {
				t.Errorf("%s: pr = %+v, want %+v", c.file, ev.PR, c.pr)
				continue
			}
			got, want := *ev.PR, *c.pr
			got.UpdatedAt, want.UpdatedAt = time.Time{}, time.Time{}
			if got != want {
				t.Errorf("%s: pr = %+v, want %+v", c.file, got, want)
			}
		case c.run != nil:
			if ev.Run == nil || !ev.Run.UpdatedAt.Equal(c.run.UpdatedAt) {
				t.Errorf("%s: run = %+v, want %+v", c.file, ev.Run, c.run)
				continue
			}
			got, want := *ev.Run, *c.run
			got.UpdatedAt, want.UpdatedAt = time.Time{}, time.Time{}
			if got != want {
				t.Errorf("%s: run = %+v, want %+v", c.file, got, want)
			}
		}
	}
}

// Only the name of a commit author is kept, never an address.
func TestParsePushAuthorNames(t *testing.T) {
	push := func(author string) []byte {
		return []byte(`{"object_kind":"push","ref":"refs/heads/main","after":"abc","checkout_sha":"abc","project":{"id":1,"path_with_namespace":"a/b","web_url":"http://x/a/b"},` +
			`"commits":[{"id":"abc","message":"m","url":"u","timestamp":"2026-12-03T10:00:00Z","author":` + author + `}]}`)
	}
	for name, c := range map[string]struct{ author, want string }{
		"name":              {`{"name":"Ann","email":"ann@x.io"}`, "Ann"},
		"name with address": {`{"name":"Ann <ann@x.io>","email":"ann@x.io"}`, "Ann"},
		"address as name":   {`{"name":"ann@x.io","email":"ann@x.io"}`, ""},
		"no name":           {`{"email":"ann@x.io"}`, ""},
		"no author":         {`null`, ""},
	} {
		evs, err := provider(t).Parse("Push Hook", push(c.author))
		if err != nil || len(evs) != 1 || len(evs[0].Commits) != 1 {
			t.Fatalf("%s: evs = %+v, err = %v", name, evs, err)
		}
		if got := evs[0].Commits[0].Author; got != c.want {
			t.Errorf("%s: author = %q, want %q", name, got, c.want)
		}
	}
}

func TestParsePushCommits(t *testing.T) {
	ev := parse(t, "Push Hook", "push.json")
	want := []githost.Commit{
		{
			SHA: "b6568db1bc1dcd7f8b4d5a946b0b91f9dacd7327", Author: "Jordi Mallach",
			Message: "Update Catalan translation to e38cb41.\n\nSee https://gitlab.com/gitlab-org/gitlab for more information",
			URL:     "http://example.com/mike/diaspora/commit/b6568db1bc1dcd7f8b4d5a946b0b91f9dacd7327", At: at("2011-12-12T14:27:31+02:00"),
		},
		{
			SHA: pushSHA, Author: "GitLab dev user", Message: "fixed readme",
			URL: "http://example.com/mike/diaspora/commit/" + pushSHA, At: at("2012-01-03T23:36:29+02:00"),
		},
	}
	if len(ev.Commits) != len(want) {
		t.Fatalf("commits = %d, want %d", len(ev.Commits), len(want))
	}
	for i, w := range want {
		got := ev.Commits[i]
		if !got.At.Equal(w.At) {
			t.Errorf("commit %d: at %v, want %v", i, got.At, w.At)
		}
		got.At, w.At = time.Time{}, time.Time{}
		if got != w {
			t.Errorf("commit %d = %+v, want %+v", i, got, w)
		}
		// Only the author name is kept, never the address.
		if strings.Contains(got.Author, "@") {
			t.Errorf("commit %d: author %q holds an address", i, got.Author)
		}
	}
	// A delete carries no commits and no head.
	if del := parse(t, "Push Hook", "push_delete.json"); len(del.Commits) != 0 || del.HeadSHA != "" {
		t.Errorf("delete = %+v", del)
	}
}

func TestParseIgnored(t *testing.T) {
	p := provider(t)
	for _, c := range []struct{ eventType, file, want string }{
		{"Tag Push Hook", "tag_push.json", githost.ReasonEventNotHandled},
		{"Note Hook", "mr_open.json", githost.ReasonEventNotHandled},
		{"Merge Request Hook", "mr_approved.json", "merge request approval"},
	} {
		_, err := p.Parse(c.eventType, fixture(t, c.file))
		if !errors.Is(err, githost.ErrIgnored) || err.Error() != c.want {
			t.Errorf("%s as %s: err = %v, want ignored with %q", c.file, c.eventType, err, c.want)
		}
	}
}

func TestMergeRequestMapping(t *testing.T) {
	mr := func(state, action, flags string) []byte {
		return []byte(`{"object_kind":"merge_request","project":{"id":2,"path_with_namespace":"a/b","web_url":"http://h/a/b"},` +
			`"object_attributes":{"iid":3,"title":"t","description":"d","state":"` + state + `","action":"` + action + `",` + flags +
			`"source_branch":"x","url":"http://h/a/b/-/merge_requests/3","updated_at":"2026-01-16T05:56:25.000Z","last_commit":{"id":"abc"}}}`)
	}
	for _, c := range []struct {
		state, action, flags string
		want                 githost.PRState
	}{
		{"opened", "open", "", githost.PROpen},
		{"opened", "reopen", "", githost.PROpen},
		{"locked", "update", "", githost.PROpen},
		{"opened", "update", `"draft":true,`, githost.PRDraft},
		{"opened", "update", `"work_in_progress":true,`, githost.PRDraft},
		{"locked", "update", `"draft":true,`, githost.PRDraft},
		{"merged", "merge", "", githost.PRMerged},
		{"closed", "close", "", githost.PRClosed},
	} {
		evs, err := provider(t).Parse("Merge Request Hook", mr(c.state, c.action, c.flags))
		if err != nil || len(evs) != 1 || evs[0].PR == nil || evs[0].PR.State != c.want {
			t.Errorf("%s/%s/%s: evs = %+v, err = %v, want %s", c.state, c.action, c.flags, evs, err, c.want)
		}
	}
	for _, action := range []string{"approved", "unapproved", "approval", "unapproval"} {
		_, err := provider(t).Parse("Merge Request Hook", mr("opened", action, ""))
		if !errors.Is(err, githost.ErrIgnored) || err.Error() != "merge request approval" {
			t.Errorf("action %s: err = %v", action, err)
		}
	}
	if _, err := provider(t).Parse("Merge Request Hook", mr("strange", "update", "")); !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("unknown state: err = %v, want ErrIgnored", err)
	}
}

// A merge request without its last commit still has a state to apply: the
// head is empty and the stored one stays. Without a source branch it is broken.
func TestMergeRequestWithoutLastCommit(t *testing.T) {
	body := string(fixture(t, "mr_closed.json"))
	start, end := strings.Index(body, `"last_commit": {`), strings.Index(body, `"action"`)
	if start < 0 || end < start {
		t.Fatal("fixture has no last_commit")
	}
	for name, mr := range map[string]string{
		"null":    body[:start] + `"last_commit": null,` + "\n    " + body[end:],
		"missing": body[:start] + body[end:],
		"empty":   body[:start] + `"last_commit": {},` + "\n    " + body[end:],
	} {
		evs, err := provider(t).Parse("Merge Request Hook", []byte(mr))
		if err != nil || len(evs) != 1 || evs[0].PR == nil {
			t.Fatalf("%s: evs = %+v, err = %v", name, evs, err)
		}
		if pr := evs[0].PR; pr.HeadSHA != "" || pr.State != githost.PRClosed || pr.HeadBranch != "feature/booking-validation" {
			t.Errorf("%s: pr = %+v, want closed with an empty head", name, pr)
		}
	}
	noBranch := strings.Replace(body, `"source_branch": "feature/booking-validation"`, `"source_branch": ""`, 1)
	if _, err := provider(t).Parse("Merge Request Hook", []byte(noBranch)); err == nil || errors.Is(err, githost.ErrIgnored) {
		t.Errorf("no source branch: err = %v, want an error", err)
	}
}

func TestPipelineMapping(t *testing.T) {
	run := func(status, extra string) []byte {
		return []byte(`{"object_kind":"pipeline","project":{"id":1,"path_with_namespace":"a/b","web_url":"http://h/a/b/"},` +
			`"object_attributes":{"id":7,"sha":"abc","status":"` + status + `","created_at":"2026-01-16T05:56:25Z"` + extra + `}}`)
	}
	for status, want := range map[string]githost.CIStatus{
		"created": githost.CIQueued, "waiting_for_resource": githost.CIQueued, "preparing": githost.CIQueued,
		"pending": githost.CIQueued, "scheduled": githost.CIQueued, "manual": githost.CIQueued,
		"running": githost.CIRunning, "success": githost.CIPassed, "failed": githost.CIFailed,
		"canceled": githost.CICanceled, "canceling": githost.CICanceled, "skipped": githost.CISkipped,
	} {
		evs, err := provider(t).Parse("Pipeline Hook", run(status, ""))
		if err != nil || len(evs) != 1 || evs[0].Run.Status != want {
			t.Errorf("%s: evs = %+v, err = %v, want %s", status, evs, err, want)
		}
	}
	if _, err := provider(t).Parse("Pipeline Hook", run("strange", "")); !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("unknown status: err = %v, want ErrIgnored", err)
	}
	// No name falls back to "Pipeline", no url to the pipeline page of the project.
	evs, err := provider(t).Parse("Pipeline Hook", run("success", ""))
	if err != nil {
		t.Fatal(err)
	}
	if r := evs[0].Run; r.Name != "Pipeline" || r.URL != "http://h/a/b/-/pipelines/7" || r.ExternalID != "7" {
		t.Errorf("fallbacks: run = %+v", r)
	}
	evs, err = provider(t).Parse("Pipeline Hook", run("success", `,"name":"nightly","url":"http://ci/p/7"`))
	if err != nil || evs[0].Run.Name != "nightly" || evs[0].Run.URL != "http://ci/p/7" {
		t.Errorf("name and url: evs = %+v, err = %v", evs, err)
	}
}

// Older GitLab versions write times as "2006-01-02 15:04:05 UTC", some with a
// numeric offset instead of the zone name.
func TestGitLabOldTimeFormat(t *testing.T) {
	ev := parse(t, "Merge Request Hook", "mr_old_time.json")
	if want := at("2026-01-16T05:56:25Z"); !ev.PR.UpdatedAt.Equal(want) {
		t.Errorf("merge request updated at %v, want %v", ev.PR.UpdatedAt, want)
	}
	ev = parse(t, "Pipeline Hook", "pipeline_old_time.json")
	if want := at("2016-08-12T15:26:29Z"); !ev.Run.UpdatedAt.Equal(want) {
		t.Errorf("pipeline updated at %v, want %v", ev.Run.UpdatedAt, want)
	}
	body := `{"object_kind":"pipeline","project":{"id":1,"path_with_namespace":"a/b","web_url":"http://h/a/b"},` +
		`"object_attributes":{"id":7,"sha":"abc","status":"running","created_at":"2016-08-12 17:23:28 +0200","finished_at":null}}`
	evs, err := provider(t).Parse("Pipeline Hook", []byte(body))
	if err != nil || !evs[0].Run.UpdatedAt.Equal(at("2016-08-12T15:23:28Z")) {
		t.Errorf("numeric offset: evs = %+v, err = %v", evs, err)
	}
	for _, c := range []struct {
		name, time string
		ok         bool
	}{
		{"UTC", "2016-08-12 15:23:28 UTC", true},
		{"other zone name", "2016-08-12 17:23:28 CEST", false},
		{"unparsable", "yesterday", false},
	} {
		doc := strings.Replace(body, "2016-08-12 17:23:28 +0200", c.time, 1)
		evs, err := provider(t).Parse("Pipeline Hook", []byte(doc))
		switch {
		case c.ok && (err != nil || !evs[0].Run.UpdatedAt.Equal(at("2016-08-12T15:23:28Z"))):
			t.Errorf("%s: evs = %+v, err = %v", c.name, evs, err)
		case !c.ok && (err == nil || errors.Is(err, githost.ErrIgnored)):
			t.Errorf("%s: err = %v, want a parse error", c.name, err)
		}
	}
}

func TestParseBrokenJSON(t *testing.T) {
	p := provider(t)
	for _, e := range []string{"Push Hook", "Merge Request Hook", "Pipeline Hook"} {
		_, err := p.Parse(e, []byte(`{"object_kind": `))
		if err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s: err = %v, want a parse error", e, err)
		}
	}
	if _, err := p.Parse("Push Hook", []byte(`{"object_kind":"push","ref":"refs/heads/x","after":"abc"}`)); err == nil || errors.Is(err, githost.ErrIgnored) {
		t.Errorf("push without project: err = %v", err)
	}
}

func TestBranchURL(t *testing.T) {
	p := provider(t)
	for branch, want := range map[string]string{
		"main":          "https://gitlab.com/acme/app/-/tree/main",
		"feature/yal-6": "https://gitlab.com/acme/app/-/tree/feature/yal-6",
		"feature/a b":   "https://gitlab.com/acme/app/-/tree/feature/a%20b",
		"a b#c?":        "https://gitlab.com/acme/app/-/tree/a%20b%23c%3F",
	} {
		if got := p.BranchURL("https://gitlab.com/acme/app", branch); got != want {
			t.Errorf("BranchURL(%q) = %q, want %q", branch, got, want)
		}
	}
	if got := p.BranchURL("https://gitlab.com/acme/app/", "main"); got != "https://gitlab.com/acme/app/-/tree/main" {
		t.Errorf("trailing slash: %q", got)
	}
}

// The event header is not authenticated apart from the token: a body sent
// under another event type must not change its meaning.
func TestGitLabHeaderMismatch(t *testing.T) {
	p := provider(t)
	for _, c := range []struct{ eventType, file string }{
		{"Push Hook", "mr_open.json"},
		{"Push Hook", "pipeline_success.json"},
		{"Push Hook", "tag_push.json"},
		{"Merge Request Hook", "push.json"},
		{"Merge Request Hook", "pipeline_success.json"},
		{"Merge Request Hook", "tag_push.json"},
		{"Pipeline Hook", "push.json"},
		{"Pipeline Hook", "mr_open.json"},
		{"Pipeline Hook", "tag_push.json"},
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
