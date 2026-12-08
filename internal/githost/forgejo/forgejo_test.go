package forgejo_test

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
	_ "github.com/askuksov/yalkos/internal/githost/forgejo"
)

func provider(t *testing.T) githost.Provider {
	t.Helper()
	p, ok := githost.Lookup("forgejo")
	if !ok {
		t.Fatal("forgejo provider not registered")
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

var wantRepo = githost.Repo{ExternalID: "42", FullName: "acme/app", URL: "https://forgejo.test/acme/app"}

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
		"not hex":        {http.Header{"X-Hub-Signature-256": {"sha256=zz" + good[2:]}}, false},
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
	h := http.Header{"X-Forgejo-Delivery": {"d-1"}, "X-Forgejo-Event": {"pull_request"}, "X-Forgejo-Event-Type": {"pull_request_sync"}}
	if p.DeliveryID(h) != "d-1" || p.EventType(h) != "pull_request_sync" {
		t.Fatalf("DeliveryID = %q, EventType = %q", p.DeliveryID(h), p.EventType(h))
	}
	if got := p.EventType(http.Header{"X-Forgejo-Event": {"push"}}); got != "push" {
		t.Fatalf("EventType fallback = %q", got)
	}
	for _, e := range []string{"push", "create", "delete", "pull_request", "pull_request_sync", "action_run_success", "action_run_failure", "action_run_recover"} {
		if !p.Handles(e) {
			t.Errorf("Handles(%q) = false", e)
		}
	}
	for _, e := range []string{"issues", "pull_request_comment", "release", ""} {
		if p.Handles(e) {
			t.Errorf("Handles(%q) = true", e)
		}
	}
}

func TestParsePush(t *testing.T) {
	ev := parse(t, "push", "push.json")
	if ev.Kind != githost.KindPush || ev.Repo != wantRepo || ev.Branch != "yal-6-links" || ev.HeadSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("event = %+v", ev)
	}
	if len(ev.Commits) != 2 {
		t.Fatalf("commits = %d", len(ev.Commits))
	}
	c := ev.Commits[0]
	at := time.Date(2026, 12, 3, 19, 10, 0, 0, time.UTC)
	if c.SHA != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || c.Message != "Parse mentions YAL-6\n\nLonger body\n" ||
		c.URL != "https://forgejo.test/acme/app/commit/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || c.Author != "Ann Dev" || !c.At.Equal(at) {
		t.Fatalf("commit = %+v", c)
	}
}

func TestParseBranchCreateDelete(t *testing.T) {
	ev := parse(t, "create", "create.json")
	if ev.Kind != githost.KindBranchCreate || ev.Branch != "yal-6-links" || ev.HeadSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" || ev.Repo != wantRepo {
		t.Fatalf("create = %+v", ev)
	}
	ev = parse(t, "delete", "delete.json")
	if ev.Kind != githost.KindBranchDelete || ev.Branch != "yal-6-links" || ev.Repo != wantRepo {
		t.Fatalf("delete = %+v", ev)
	}
	ev = parse(t, "push", "push_delete.json")
	if ev.Kind != githost.KindBranchDelete || ev.Branch != "old" {
		t.Fatalf("push with zero after = %+v", ev)
	}
}

func TestParseTagIgnored(t *testing.T) {
	p := provider(t)
	for e, f := range map[string]string{"push": "push_tag.json", "create": "create_tag.json"} {
		if _, err := p.Parse(e, fixture(t, f)); !errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s: err = %v, want ErrIgnored", f, err)
		}
	}
}

func TestParsePullRequest(t *testing.T) {
	for file, want := range map[string]githost.PRState{
		"pr_opened.json": githost.PROpen, "pr_edited.json": githost.PROpen, "pr_synchronized.json": githost.PROpen,
		"pr_draft.json": githost.PRDraft, "pr_merged.json": githost.PRMerged, "pr_closed.json": githost.PRClosed,
		// The state comes from the body: a merged pull request that is edited stays merged.
		"pr_edited_after_merge.json": githost.PRMerged,
	} {
		ev := parse(t, "pull_request", file)
		pr := ev.PR
		if ev.Kind != githost.KindPullRequest || ev.Repo != wantRepo || pr == nil || pr.State != want {
			t.Fatalf("%s: event = %+v, pr = %+v", file, ev, pr)
		}
		if pr.Number != 7 || pr.Title != "Link commits to issues" || pr.Body != "Closes YAL-6" || pr.HeadBranch != "yal-6-links" ||
			pr.HeadSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" || pr.URL != "https://forgejo.test/acme/app/pulls/7" ||
			!pr.UpdatedAt.Equal(time.Date(2026, 12, 3, 19, 20, 0, 0, time.UTC)) {
			t.Fatalf("%s: pr = %+v", file, pr)
		}
	}
	if _, err := provider(t).Parse("pull_request", fixture(t, "pr_assigned.json")); !errors.Is(err, githost.ErrIgnored) {
		t.Fatalf("assigned: err = %v, want ErrIgnored", err)
	}
	if ev := parse(t, "pull_request_sync", "pr_synchronized.json"); ev.PR == nil || ev.PR.State != githost.PROpen {
		t.Fatalf("pull_request_sync = %+v", ev)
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
	_, err = provider(t).Parse("pull_request", withPR(t, "pr_opened.json", map[string]any{"state": nil}))
	if !errors.Is(err, githost.ErrIgnored) {
		t.Errorf("no state: err = %v, want ErrIgnored", err)
	}
}

// A webhook set to application/x-www-form-urlencoded wraps the JSON in a
// payload field.
func TestParseFormEncodedBody(t *testing.T) {
	for _, e := range []string{"push", "create", "delete", "pull_request", "pull_request_sync", "action_run_success", "workflow_run_success"} {
		_, err := provider(t).Parse(e, []byte("payload=%7B%22ref%22%3A%22refs%2Fheads%2Fmain%22%7D"))
		if err == nil || errors.Is(err, githost.ErrIgnored) || err.Error() != "content type must be application/json" {
			t.Errorf("%s: err = %v, want the content type error", e, err)
		}
	}
}

// Only the name of a commit author is kept, never an address.
func TestParsePushAuthorNames(t *testing.T) {
	push := func(author string) []byte {
		return []byte(`{"ref":"refs/heads/main","after":"abc","repository":{"id":1,"full_name":"a/b","html_url":"https://forgejo.test/a/b"},` +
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

func TestParseCIRun(t *testing.T) {
	for typ, want := range map[string]githost.CIStatus{
		"action_run_failure": githost.CIFailed, "action_run_success": githost.CIPassed, "action_run_recover": githost.CIPassed,
	} {
		ev := parse(t, typ, typ+".json")
		r := ev.Run
		if ev.Kind != githost.KindCIRun || ev.Repo != wantRepo || r == nil || r.Status != want {
			t.Fatalf("%s: event = %+v, run = %+v", typ, ev, r)
		}
		if r.ExternalID != "55" || r.Name != "ci.yml" || r.CommitSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ||
			r.URL != "https://forgejo.test/acme/app/actions/runs/12" || !r.UpdatedAt.Equal(time.Date(2026, 12, 3, 19, 15, 0, 0, time.UTC)) {
			t.Fatalf("%s: run = %+v", typ, r)
		}
	}
}

func TestParseBrokenJSON(t *testing.T) {
	p := provider(t)
	for _, e := range []string{"push", "create", "delete", "pull_request", "action_run_success"} {
		_, err := p.Parse(e, []byte(`{"ref": `))
		if err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s: err = %v, want a parse error", e, err)
		}
	}
	if _, err := p.Parse("push", []byte(`{"ref": "refs/heads/x"}`)); err == nil {
		t.Error("push without repository accepted")
	}
}

func TestBranchURL(t *testing.T) {
	p := provider(t)
	for branch, want := range map[string]string{
		"main":          "https://forgejo.test/acme/app/src/branch/main",
		"feature/yal-6": "https://forgejo.test/acme/app/src/branch/feature/yal-6",
		"a b#c?":        "https://forgejo.test/acme/app/src/branch/a%20b%23c%3F",
	} {
		if got := p.BranchURL("https://forgejo.test/acme/app", branch); got != want {
			t.Errorf("BranchURL(%q) = %q, want %q", branch, got, want)
		}
	}
}

// The event type header is not signed: a signed body sent under another
// event type must not change its meaning.
func TestHeaderMustMatchBody(t *testing.T) {
	p := provider(t)
	for _, c := range []struct{ eventType, file string }{
		{"action_run_success", "action_run_failure.json"},
		{"action_run_failure", "action_run_success.json"},
		{"action_run_recover", "action_run_failure.json"},
		{"delete", "create.json"},
		{"create", "delete.json"},
		{"push", "create.json"},
		{"pull_request", "push.json"},
		{"create", "push.json"},
	} {
		_, err := p.Parse(c.eventType, fixture(t, c.file))
		if err == nil || errors.Is(err, githost.ErrIgnored) {
			t.Errorf("%s as %s: err = %v, want a mismatch error", c.file, c.eventType, err)
		}
	}
}

func TestParseWorkflowRun(t *testing.T) {
	for typ, want := range map[string]githost.CIStatus{
		"workflow_run_waiting": githost.CIQueued, "workflow_run_blocked": githost.CIQueued, "workflow_run_running": githost.CIRunning,
		"workflow_run_success": githost.CIPassed, "workflow_run_failure": githost.CIFailed,
		"workflow_run_cancelled": githost.CICanceled, "workflow_run_skipped": githost.CISkipped,
	} {
		if !provider(t).Handles(typ) {
			t.Fatalf("Handles(%q) = false", typ)
		}
		ev := parse(t, typ, typ+".json")
		r := ev.Run
		if ev.Kind != githost.KindCIRun || ev.Repo != wantRepo || r == nil || r.Status != want || r.Legacy {
			t.Fatalf("%s: event = %+v, run = %+v", typ, ev, r)
		}
		if r.ExternalID != "56" || r.Name != "ci.yml" || r.CommitSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ||
			r.URL != "https://forgejo.test/acme/app/actions/runs/13" || !r.UpdatedAt.Equal(time.Date(2026, 12, 3, 19, 15, 0, 0, time.UTC)) {
			t.Fatalf("%s: run = %+v", typ, r)
		}
	}
	// The status in the body must match the event type.
	if _, err := provider(t).Parse("workflow_run_success", fixture(t, "workflow_run_failure.json")); err == nil || errors.Is(err, githost.ErrIgnored) {
		t.Fatalf("mismatch: err = %v", err)
	}
	// The older action run events are marked legacy.
	if ev := parse(t, "action_run_failure", "action_run_failure.json"); !ev.Run.Legacy {
		t.Fatal("action_run event not legacy")
	}
	for _, e := range []string{"workflow_job_running", "workflow_run_unknown"} {
		if provider(t).Handles(e) {
			t.Errorf("Handles(%q) = true", e)
		}
	}
}

// Forgejo 17 sends the full ref name in create and delete events.
func TestParseBranchEventsWithFullRef(t *testing.T) {
	ev := parse(t, "create", "create_full_ref.json")
	if ev.Kind != githost.KindBranchCreate || ev.Branch != "yal-6-links" {
		t.Fatalf("create = %+v", ev)
	}
	ev = parse(t, "delete", "delete_full_ref.json")
	if ev.Kind != githost.KindBranchDelete || ev.Branch != "yal-6-links" {
		t.Fatalf("delete = %+v", ev)
	}
	if _, err := provider(t).Parse("create", fixture(t, "create_tag_full_ref.json")); !errors.Is(err, githost.ErrIgnored) {
		t.Fatalf("tag with full ref: err = %v", err)
	}
}

// withTop returns a fixture with the given top-level fields replaced.
func withTop(t *testing.T, file string, fields map[string]any) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, file), &doc); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		doc[k] = v
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseIgnoredReasons(t *testing.T) {
	for _, c := range []struct {
		eventType, file string
		fields          map[string]any
		want            string
	}{
		{"pull_request", "pr_assigned.json", nil, "pull request action assigned"},
		{"pull_request", "pr_opened.json", map[string]any{"action": ""}, "pull request without action"},
		{"push", "push_tag.json", nil, "tag push"},
		{"create", "create_tag.json", nil, "tag create"},
		{"create", "create_tag_full_ref.json", nil, "tag create"},
		{"delete", "delete.json", map[string]any{"ref_type": "tag"}, "tag delete"},
		{"create", "create.json", map[string]any{"ref": ""}, "branch ref missing"},
		{"create", "create.json", map[string]any{"ref": "refs/tags/x"}, "branch ref refs/tags/x not handled"},
		{"create", "create.json", map[string]any{"ref_type": "other"}, "ref type other not handled"},
		{"issues", "push.json", nil, githost.ReasonEventNotHandled},
	} {
		_, err := provider(t).Parse(c.eventType, withTop(t, c.file, c.fields))
		if !errors.Is(err, githost.ErrIgnored) || err.Error() != c.want {
			t.Errorf("%s %s: err = %v, want ignored with %q", c.eventType, c.file, err, c.want)
		}
	}
}
