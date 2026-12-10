package bitbucket_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/githost"
	_ "github.com/askuksov/yalkos/internal/githost/bitbucket"
)

func provider(t *testing.T) githost.Provider {
	t.Helper()
	p, ok := githost.Lookup("bitbucket")
	if !ok {
		t.Fatal("bitbucket provider not registered")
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

func parseAll(t *testing.T, eventKey, file string) []githost.Event {
	t.Helper()
	evs, err := provider(t).Parse(eventKey, fixture(t, file))
	if err != nil {
		t.Fatalf("Parse %s: %v", file, err)
	}
	if len(evs) == 0 {
		t.Fatalf("Parse %s: no events and no error", file)
	}
	return evs
}

func parse(t *testing.T, eventKey, file string) githost.Event {
	t.Helper()
	evs := parseAll(t, eventKey, file)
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

var repo = githost.Repo{ExternalID: "1111", FullName: "workspace_name/repo_name", URL: "https://bitbucket.org/workspace_name/repo_name"}

const (
	headSHA   = "709d658dc5b6d6afcd46049c2f332ee3f515a67d"
	searchSHA = "a5f6c0dd1bd1b1e3a4b8c2f3e5d9a7c1b6e4f203"
	statusSHA = "9fec847784abb10b2fa567ee63b85bd238955d0e"
)

func hmacHex(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func sign(secret string, body []byte) string {
	return "sha256=" + hmacHex(secret, body)
}

func TestVerify(t *testing.T) {
	p := provider(t)
	body := []byte(`{"a":1}`)
	good := sign("s3cret", body)
	cases := map[string]struct {
		secret string
		header http.Header
		want   bool
	}{
		"right signature":    {"s3cret", http.Header{"X-Hub-Signature": {good}}, true},
		"wrong secret":       {"other", http.Header{"X-Hub-Signature": {good}}, false},
		"other body":         {"s3cret", http.Header{"X-Hub-Signature": {sign("s3cret", []byte(`{"a":2}`))}}, false},
		"missing header":     {"s3cret", http.Header{}, false},
		"no prefix":          {"s3cret", http.Header{"X-Hub-Signature": {strings.TrimPrefix(good, "sha256=")}}, false},
		"not hex":            {"s3cret", http.Header{"X-Hub-Signature": {"sha256=zz"}}, false},
		"empty secret":       {"", http.Header{"X-Hub-Signature": {sign("", body)}}, false},
		"only the 256 name":  {"s3cret", http.Header{"X-Hub-Signature-256": {good}}, false},
		"only the Forgejo":   {"s3cret", http.Header{"X-Forgejo-Signature": {strings.TrimPrefix(good, "sha256=")}}, false},
		"sha1 style header":  {"s3cret", http.Header{"X-Hub-Signature": {"sha1=" + strings.TrimPrefix(good, "sha256=")}}, false},
		"upper-case prefix":  {"s3cret", http.Header{"X-Hub-Signature": {"SHA256=" + strings.TrimPrefix(good, "sha256=")}}, false},
		"empty header value": {"s3cret", http.Header{"X-Hub-Signature": {""}}, false},
	}
	for name, c := range cases {
		if got := p.Verify(c.secret, c.header, body); got != c.want {
			t.Errorf("%s: Verify = %v, want %v", name, got, c.want)
		}
	}
}

func TestHeaders(t *testing.T) {
	p := provider(t)
	h := http.Header{"X-Request-Uuid": {"u-1"}, "X-Event-Key": {"repo:push"}}
	if p.DeliveryID(h) != "u-1" || p.EventType(h) != "repo:push" {
		t.Fatalf("DeliveryID = %q, EventType = %q", p.DeliveryID(h), p.EventType(h))
	}
	if got := p.DeliveryID(http.Header{}); got != "" {
		t.Errorf("DeliveryID without headers = %q", got)
	}
	for _, e := range []string{
		"repo:push", "pullrequest:created", "pullrequest:updated", "pullrequest:fulfilled", "pullrequest:rejected",
		"repo:commit_status_created", "repo:commit_status_updated",
	} {
		if !p.Handles(e) {
			t.Errorf("Handles(%q) = false", e)
		}
	}
	for _, e := range []string{
		"repo:fork", "repo:updated", "repo:commit_comment_created", "pullrequest:approved", "pullrequest:comment_created",
		"pullrequest:changes_request_created", "issue:created", "push", "",
	} {
		if p.Handles(e) {
			t.Errorf("Handles(%q) = true", e)
		}
	}
}

func TestParse(t *testing.T) {
	wantPR := func(state githost.PRState, title, updated string) *githost.PullRequest {
		return &githost.PullRequest{
			Number: 1, Title: title, Body: "Description of pull request", HeadBranch: "branch2", HeadSHA: "d3022fc0ca3d",
			URL: "https://bitbucket.org/workspace_name/repo_name/pull-requests/1", State: state, UpdatedAt: at(updated),
		}
	}
	const created, later = "2015-04-06T15:23:38.205705Z", "2015-04-07T09:00:00Z"
	const title = "Title of pull request"
	wantRun := func(status githost.CIStatus, sha, updated string) *githost.CIRun {
		return &githost.CIRun{
			ExternalID: statusSHA + ":mybuildtool", Name: "Unit Tests (Python)", CommitSHA: sha,
			URL: "https://my-build-tool.com/builds/MY-PROJECT/BUILD-792", Status: status, UpdatedAt: at(updated), Kind: githost.CIKindStatus,
		}
	}
	cases := []struct {
		eventKey, file string
		kind           githost.Kind
		branch, head   string
		pr             *githost.PullRequest
		run            *githost.CIRun
	}{
		{"repo:push", "push.json", githost.KindPush, "name-of-branch", headSHA, nil, nil},
		{"repo:push", "push_delete.json", githost.KindBranchDelete, "name-of-branch", "", nil, nil},
		{"repo:push", "push_tag_and_branch.json", githost.KindPush, "feature/search", searchSHA, nil, nil},
		{"pullrequest:created", "pr_created.json", githost.KindPullRequest, "", "", wantPR(githost.PROpen, title, created), nil},
		{"pullrequest:updated", "pr_updated.json", githost.KindPullRequest, "", "", wantPR(githost.PROpen, "New title of pull request", later), nil},
		{"pullrequest:updated", "pr_draft.json", githost.KindPullRequest, "", "", wantPR(githost.PRDraft, title, created), nil},
		{"pullrequest:fulfilled", "pr_fulfilled.json", githost.KindPullRequest, "", "", wantPR(githost.PRMerged, title, created), nil},
		{"pullrequest:rejected", "pr_rejected.json", githost.KindPullRequest, "", "", wantPR(githost.PRClosed, title, created), nil},
		{"pullrequest:rejected", "pr_superseded.json", githost.KindPullRequest, "", "", wantPR(githost.PRClosed, title, created), nil},
		{"repo:commit_status_updated", "status_updated.json", githost.KindCIRun, "", "", nil, wantRun(githost.CIPassed, statusSHA, "2015-11-20T08:01:16.433108Z")},
		{"repo:commit_status_updated", "status_failed.json", githost.KindCIRun, "", "", nil, wantRun(githost.CIFailed, statusSHA, "2015-11-20T08:01:16.433108Z")},
		{"repo:commit_status_updated", "status_stopped.json", githost.KindCIRun, "", "", nil, wantRun(githost.CICanceled, statusSHA, "2015-11-20T08:01:16.433108Z")},
	}
	for _, c := range cases {
		ev := parse(t, c.eventKey, c.file)
		if ev.Kind != c.kind || ev.Repo != repo || ev.Branch != c.branch || ev.HeadSHA != c.head {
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

// The page's own commit status example has no commit object: the hash comes
// from the link to the commit; the created event reports a running build.
func TestStatusCommitFromLink(t *testing.T) {
	ev := parse(t, "repo:commit_status_created", "status_created.json")
	r := ev.Run
	if r == nil || r.Status != githost.CIRunning || r.CommitSHA != statusSHA || r.ExternalID != statusSHA+":mybuildtool" ||
		r.URL != "https://my-build-tool.com/builds/MY-PROJECT/BUILD-777" || !r.UpdatedAt.Equal(at("2015-11-19T20:37:35.547563Z")) {
		t.Fatalf("run = %+v", r)
	}
	// The commit object, when present, wins over the link.
	const other = "1111111111111111111111111111111111111111"
	body := strings.Replace(string(fixture(t, "status_failed.json")), `"hash": "`+statusSHA, `"hash": "`+other, 1)
	evs, err := provider(t).Parse("repo:commit_status_updated", []byte(body))
	if err != nil || evs[0].Run.CommitSHA != other {
		t.Fatalf("commit.hash: evs = %+v, err = %v", evs, err)
	}
}

// The link to the commit stands in for the missing commit object only when
// it ends with a hash.
func TestStatusCommitLinkNeedsHexHash(t *testing.T) {
	link := "http://api.bitbucket.org/2.0/repositories/tk/test/commit/"
	body := func(last string) []byte {
		return []byte(strings.Replace(string(fixture(t, "status_created.json")), link+statusSHA, link+last, 1))
	}
	for _, last := range []string{"not-a-sha", "zzzzzzzzzzzz", "abc123", strings.Repeat("a", 65), "commits"} {
		_, err := provider(t).Parse("repo:commit_status_created", body(last))
		if err == nil || err.Error() != "payload has no commit status" {
			t.Errorf("segment %q: err = %v, want no commit status", last, err)
		}
	}
	for _, last := range []string{"9fec847784ab", "9FEC847784AB", "abcdef1", strings.Repeat("a", 64)} {
		evs, err := provider(t).Parse("repo:commit_status_created", body(last))
		if err != nil || len(evs) != 1 || evs[0].Run == nil || evs[0].Run.CommitSHA != strings.ToLower(last) {
			t.Errorf("segment %q: evs = %+v, err = %v", last, evs, err)
		}
	}
}

func TestStatusMapping(t *testing.T) {
	body := func(state string) []byte {
		return []byte(`{"repository":{"uuid":"{r}","full_name":"a/b","links":{"html":{"href":"https://bitbucket.org/a/b"}}},` +
			`"commit_status":{"name":"n","state":"` + state + `","key":"k","url":"http://ci/1","updated_on":"2015-11-19T20:37:35.547563+00:00",` +
			`"commit":{"hash":"abc"}}}`)
	}
	for state, want := range map[string]githost.CIStatus{
		"INPROGRESS": githost.CIRunning, "SUCCESSFUL": githost.CIPassed, "FAILED": githost.CIFailed, "STOPPED": githost.CICanceled,
	} {
		evs, err := provider(t).Parse("repo:commit_status_created", body(state))
		if err != nil || len(evs) != 1 || evs[0].Run.Status != want || evs[0].Run.ExternalID != "abc:k" || evs[0].Run.Kind != githost.CIKindStatus {
			t.Errorf("%s: evs = %+v, err = %v, want %s", state, evs, err, want)
		}
	}
	if _, err := provider(t).Parse("repo:commit_status_created", body("STRANGE")); !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("unknown state: err = %v, want ErrIgnored", err)
	}
	// No commit anywhere: nothing to hang the run on.
	noCommit := strings.Replace(string(body("FAILED")), `,"commit":{"hash":"abc"}`, "", 1)
	if _, err := provider(t).Parse("repo:commit_status_created", []byte(noCommit)); err == nil || errors.Is(err, githost.ErrIgnored) {
		t.Errorf("status without commit: err = %v, want a parse error", err)
	}
}

func TestBitbucketPushSeveralChanges(t *testing.T) {
	evs := parseAll(t, "repo:push", "push_two_changes.json")
	if len(evs) != 2 {
		t.Fatalf("events = %d, want 2", len(evs))
	}
	first, second := evs[0], evs[1]
	if first.Kind != githost.KindPush || first.Branch != "name-of-branch" || first.HeadSHA != headSHA || first.Repo != repo {
		t.Errorf("first = %+v", first)
	}
	if second.Kind != githost.KindPush || second.Branch != "feature/search" || second.HeadSHA != searchSHA || second.Repo != repo {
		t.Errorf("second = %+v", second)
	}
	// The commit list is the one of the change it sits in.
	wantFirst := []githost.Commit{{
		SHA: "03f4a7270240708834de475bcf21532d6134777e", Message: "commit message\n", Author: "Ann",
		URL: "https://bitbucket.org/user/repo/commits/03f4a7270240708834de475bcf21532d6134777e",
	}}
	wantSecond := []githost.Commit{{
		SHA: searchSHA, Message: "Add search box\n\nSecond line.\n", Author: "Bob Builder",
		URL: "https://bitbucket.org/workspace_name/repo_name/commits/" + searchSHA, At: at("2015-06-09T04:10:02+00:00"),
	}}
	for i, w := range [][]githost.Commit{wantFirst, wantSecond} {
		got := evs[i].Commits
		if len(got) != len(w) {
			t.Fatalf("change %d: commits = %+v", i, got)
		}
		if !got[0].At.Equal(w[0].At) {
			t.Errorf("change %d: commit at %v, want %v", i, got[0].At, w[0].At)
		}
		got[0].At, w[0].At = time.Time{}, time.Time{}
		if got[0] != w[0] {
			t.Errorf("change %d: commit = %+v, want %+v", i, got[0], w[0])
		}
	}
}

// A push mixing a tag and a branch gives the branch only; tags alone and a
// push without changes are ignored; a deleted tag is not a deleted branch.
func TestBitbucketPushTags(t *testing.T) {
	p := provider(t)
	evs := parseAll(t, "repo:push", "push_tag_and_branch.json")
	if len(evs) != 1 || evs[0].Branch != "feature/search" {
		t.Fatalf("events = %+v", evs)
	}
	for _, file := range []string{"push_tag.json", "push_tag_delete.json"} {
		_, err := p.Parse("repo:push", fixture(t, file))
		if !errors.Is(err, githost.ErrIgnored) || err.Error() != "tag push" {
			t.Errorf("%s: err = %v, want ignored with tag push", file, err)
		}
	}
	_, err := p.Parse("repo:push", []byte(`{"repository":{"uuid":"{r}","full_name":"a/b"},"push":{"changes":[]}}`))
	if !errors.Is(err, githost.ErrIgnored) || err.Error() != "tag push" {
		t.Errorf("no changes: err = %v, want ignored with tag push", err)
	}
}

// One push that updates a branch and deletes another gives both, in order.
func TestBitbucketPushUpdateAndDelete(t *testing.T) {
	evs := parseAll(t, "repo:push", "push_update_and_delete.json")
	if len(evs) != 2 {
		t.Fatalf("events = %d, want 2", len(evs))
	}
	if first := evs[0]; first.Kind != githost.KindPush || first.Branch != "a" || first.HeadSHA != headSHA || first.Repo != repo || len(first.Commits) != 1 {
		t.Errorf("first = %+v", first)
	}
	if second := evs[1]; second.Kind != githost.KindBranchDelete || second.Branch != "b" || second.HeadSHA != "" || second.Repo != repo || len(second.Commits) != 0 {
		t.Errorf("second = %+v", second)
	}
}

func TestBitbucketPushDelete(t *testing.T) {
	ev := parse(t, "repo:push", "push_delete.json")
	if ev.Kind != githost.KindBranchDelete || ev.Branch != "name-of-branch" || ev.HeadSHA != "" || len(ev.Commits) != 0 {
		t.Errorf("delete = %+v", ev)
	}
}

// Only the name is kept, never the address.
func TestAuthorWithoutEmail(t *testing.T) {
	push := func(author string) []byte {
		return []byte(`{"repository":{"uuid":"{r}","full_name":"a/b","links":{"html":{"href":"https://bitbucket.org/a/b"}}},` +
			`"push":{"changes":[{"old":null,"new":{"type":"branch","name":"x","target":{"hash":"abc"}},"commits":[` +
			`{"hash":"abc","message":"m","links":{"html":{"href":"u"}},"author":` + author + `}]}]}}`)
	}
	for name, c := range map[string]struct{ author, want string }{
		"name and address":          {`{"raw":"Ann <ann@x.io>"}`, "Ann"},
		"padded":                    {`{"raw":"  Ann Lee   <ann@x.io>  "}`, "Ann Lee"},
		"name only":                 {`{"raw":"  Ann  "}`, "Ann"},
		"address only":              {`{"raw":"<ann@x.io>"}`, ""},
		"user fallback":             {`{"user":{"display_name":"Ann L."}}`, "Ann L."},
		"raw wins":                  {`{"raw":"Ann <ann@x.io>","user":{"display_name":"Annie"}}`, "Ann"},
		"empty raw, user":           {`{"raw":"","user":{"display_name":"Annie"}}`, "Annie"},
		"no author":                 {`null`, ""},
		"address-only, user":        {`{"raw":"<ann@x.io>","user":{"display_name":"Annie"}}`, "Annie"},
		"address as raw":            {`{"raw":"ann@x.io","user":{"display_name":"Annie"}}`, "Annie"},
		"address as raw, no user":   {`{"raw":"ann@x.io"}`, ""},
		"address twice, user":       {`{"raw":"ann@x.io <ann@x.io>","user":{"display_name":"Annie"}}`, "Annie"},
		"address as display name":   {`{"raw":"","user":{"display_name":"ann@x.io"}}`, ""},
		"display name with address": {`{"user":{"display_name":"Annie <ann@x.io>"}}`, "Annie"},
	} {
		evs, err := provider(t).Parse("repo:push", push(c.author))
		if err != nil || len(evs) != 1 || len(evs[0].Commits) != 1 {
			t.Fatalf("%s: evs = %+v, err = %v", name, evs, err)
		}
		got := evs[0].Commits[0].Author
		if got != c.want || strings.Contains(got, "@") {
			t.Errorf("%s: author = %q, want %q", name, got, c.want)
		}
	}
}

func TestBitbucketPullRequestStates(t *testing.T) {
	pr := func(state string, draft bool) []byte {
		d := "false"
		if draft {
			d = "true"
		}
		return []byte(`{"repository":{"uuid":"{r}","full_name":"a/b","links":{"html":{"href":"https://bitbucket.org/a/b"}}},` +
			`"pullrequest":{"id":3,"title":"t","description":"d","state":"` + state + `","draft":` + d + `,` +
			`"source":{"branch":{"name":"x"},"commit":{"hash":"abcdef123456"}},"updated_on":"2015-04-06T15:23:38.205705+00:00",` +
			`"links":{"html":{"href":"https://bitbucket.org/a/b/pull-requests/3"}}}}`)
	}
	for _, c := range []struct {
		key, state string
		draft      bool
		want       githost.PRState
	}{
		{"pullrequest:created", "OPEN", false, githost.PROpen},
		{"pullrequest:updated", "OPEN", false, githost.PROpen},
		{"pullrequest:created", "OPEN", true, githost.PRDraft},
		{"pullrequest:fulfilled", "MERGED", false, githost.PRMerged},
		{"pullrequest:rejected", "DECLINED", false, githost.PRClosed},
		{"pullrequest:rejected", "SUPERSEDED", false, githost.PRClosed},
	} {
		evs, err := provider(t).Parse(c.key, pr(c.state, c.draft))
		if err != nil || len(evs) != 1 || evs[0].PR == nil || evs[0].PR.State != c.want {
			t.Errorf("%s/%s/%v: evs = %+v, err = %v, want %s", c.key, c.state, c.draft, evs, err, c.want)
		}
	}
	// A state that does not fit the event key is ignored, not guessed.
	for _, c := range []struct{ key, state string }{
		{"pullrequest:created", "MERGED"}, {"pullrequest:created", "DECLINED"}, {"pullrequest:updated", "SUPERSEDED"},
		{"pullrequest:fulfilled", "OPEN"}, {"pullrequest:fulfilled", "DECLINED"},
		{"pullrequest:rejected", "OPEN"}, {"pullrequest:rejected", "MERGED"},
	} {
		_, err := provider(t).Parse(c.key, pr(c.state, false))
		want := "pull request state " + c.state + " under " + c.key
		if !errors.Is(err, githost.ErrIgnored) || err.Error() != want {
			t.Errorf("%s with %s: err = %v, want ignored with %q", c.key, c.state, err, want)
		}
	}
	if _, err := provider(t).Parse("pullrequest:updated", pr("STRANGE", false)); err == nil {
		t.Errorf("unknown state: no error")
	}
}

func TestParseBrokenJSON(t *testing.T) {
	p := provider(t)
	for _, e := range []string{"repo:push", "pullrequest:created", "repo:commit_status_updated"} {
		_, err := p.Parse(e, []byte(`{"repository": `))
		if err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s: err = %v, want a parse error", e, err)
		}
	}
	for _, body := range []string{
		`{"push":{"changes":[{"old":null,"new":{"type":"branch","name":"x","target":{"hash":"abc"}}}]}}`, // no repository
		`{"repository":{"full_name":"a/b"},"push":{"changes":[{"old":null,"new":{"type":"branch","name":"x","target":{"hash":"abc"}}}]}}`,
		`{"repository":{"uuid":"{r}","full_name":"a/b"},"push":{"changes":[{"old":null,"new":{"type":"branch","name":"x"}}]}}`, // no head
	} {
		if _, err := p.Parse("repo:push", []byte(body)); err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s: err = %v, want a parse error", body, err)
		}
	}
	_, err := p.Parse("repo:push", []byte(`{"repository":{"uuid":"{r}","full_name":"a/b"},"push":{"changes":[{"old":null,"new":{"type":"branch","name":"x","target":{"hash":"abc"}},`+
		`"commits":[{"hash":"abc","message":"m","date":"yesterday"}]}]}}`))
	if err == nil || errors.Is(err, githost.ErrIgnored) {
		t.Errorf("unparsable commit date: err = %v, want a parse error", err)
	}
}

func TestBranchURL(t *testing.T) {
	p := provider(t)
	for branch, want := range map[string]string{
		"main":          "https://bitbucket.org/acme/app/branch/main",
		"feature/yal-6": "https://bitbucket.org/acme/app/branch/feature/yal-6",
		"feature/a b":   "https://bitbucket.org/acme/app/branch/feature/a%20b",
		"a b#c?":        "https://bitbucket.org/acme/app/branch/a%20b%23c%3F",
	} {
		if got := p.BranchURL("https://bitbucket.org/acme/app", branch); got != want {
			t.Errorf("BranchURL(%q) = %q, want %q", branch, got, want)
		}
	}
	if got := p.BranchURL("https://bitbucket.org/acme/app/", "main"); got != "https://bitbucket.org/acme/app/branch/main" {
		t.Errorf("trailing slash: %q", got)
	}
}

// The event key header is not authenticated apart from the signature over the
// body: a body sent under another event key must not change its meaning.
func TestBitbucketHeaderMismatch(t *testing.T) {
	p := provider(t)
	files := map[string][]string{
		"push":   {"push.json", "push_tag.json", "push_two_changes.json"},
		"pr":     {"pr_created.json"},
		"status": {"status_updated.json"},
	}
	for _, c := range []struct {
		eventKey string
		bodies   []string
	}{
		{"repo:push", append(files["pr"], files["status"]...)},
		{"pullrequest:created", append(files["push"], files["status"]...)},
		{"pullrequest:fulfilled", append(files["push"], files["status"]...)},
		{"repo:commit_status_created", append(files["push"], files["pr"]...)},
	} {
		for _, file := range c.bodies {
			_, err := p.Parse(c.eventKey, fixture(t, file))
			if err == nil || errors.Is(err, githost.ErrIgnored) {
				t.Errorf("%s as %s: err = %v, want a mismatch error", file, c.eventKey, err)
				continue
			}
			if err.Error() != "event type does not match the payload" {
				t.Errorf("%s as %s: err = %q", file, c.eventKey, err)
			}
		}
	}
	// A merged body under created, an open one under fulfilled: the family
	// fits, the state does not, so the event is ignored.
	for _, c := range []struct{ eventKey, file, want string }{
		{"pullrequest:created", "pr_fulfilled.json", "pull request state MERGED under pullrequest:created"},
		{"pullrequest:updated", "pr_rejected.json", "pull request state DECLINED under pullrequest:updated"},
		{"pullrequest:fulfilled", "pr_created.json", "pull request state OPEN under pullrequest:fulfilled"},
		{"pullrequest:rejected", "pr_fulfilled.json", "pull request state MERGED under pullrequest:rejected"},
	} {
		if _, err := p.Parse(c.eventKey, fixture(t, c.file)); !errors.Is(err, githost.ErrIgnored) || err.Error() != c.want {
			t.Errorf("%s as %s: err = %v, want ignored with %q", c.file, c.eventKey, err, c.want)
		}
	}
	if _, err := p.Parse("repo:fork", fixture(t, "push.json")); !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("unhandled key: err = %v, want ErrIgnored", err)
	}
}
