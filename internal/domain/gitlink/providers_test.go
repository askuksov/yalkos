package gitlink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/githost"
)

// fakeName is the stored provider name the fake takes over; the tests put the
// registry back afterwards, whatever parser package the binary imports.
const fakeName = "bitbucket"

// fakeHost is a provider whose payload lists the events Parse returns.
type fakeHost struct{}

type fakeEvent struct {
	Kind         githost.Kind `json:"kind"`
	Branch, Head string
	RepoID       string
	RepoFullName string
}

func (fakeHost) Verify(secret string, h http.Header, body []byte) bool {
	return githost.VerifyHMAC(secret, h.Get("X-Hub-Signature-256"), body)
}
func (fakeHost) DeliveryID(h http.Header) string      { return h.Get("X-Fake-Delivery") }
func (fakeHost) EventType(h http.Header) string       { return h.Get("X-Fake-Event") }
func (fakeHost) Handles(eventType string) bool        { return eventType == "multi" }
func (fakeHost) BranchURL(repo, branch string) string { return repo + "/branch/" + branch }
func (fakeHost) Parse(_ string, body []byte) ([]githost.Event, error) {
	var p struct{ Events []fakeEvent }
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	var out []githost.Event
	for _, e := range p.Events {
		repo := githost.Repo{ExternalID: e.RepoID, FullName: e.RepoFullName, URL: "https://fake.test/" + e.RepoFullName}
		out = append(out, githost.Event{Kind: e.Kind, Repo: repo, Branch: e.Branch, HeadSHA: e.Head})
	}
	return out, nil
}

// registerFake makes fakeHost the provider of fakeName until the test ends.
func registerFake(t *testing.T) string {
	t.Helper()
	prev, had := githost.Lookup(fakeName)
	githost.Register(fakeName, fakeHost{})
	t.Cleanup(func() {
		if had {
			githost.Register(fakeName, prev)
		} else {
			githost.Unregister(fakeName)
		}
	})
	return fakeName
}

func fakeEvents(events ...fakeEvent) []byte {
	body, _ := json.Marshal(map[string]any{"events": events})
	return body
}

func fakePush(branch, sha string) fakeEvent {
	return fakeEvent{Kind: githost.KindPush, Branch: branch, Head: sha, RepoID: "1", RepoFullName: "acme/app"}
}

func fakeDelete(branch string) fakeEvent {
	return fakeEvent{Kind: githost.KindBranchDelete, Branch: branch, RepoID: "1", RepoFullName: "acme/app"}
}

func (h *hookEnv) sendFake(t *testing.T, conn gitlink.Connection, secret string, body []byte) {
	t.Helper()
	h.n++
	hdr := http.Header{
		"X-Fake-Event": {"multi"}, "X-Fake-Delivery": {fmt.Sprint("fake-", h.n)},
		"X-Hub-Signature-256": {signed(secret, body)},
	}
	if res, err := h.svc.Receive(context.Background(), conn.ID, hdr, body); err != nil || res != gitlink.Accepted {
		t.Fatalf("Receive = %v, %v", res, err)
	}
	h.applyQueued(t)
}

func (h *hookEnv) fakeConnection(t *testing.T) (gitlink.Connection, string) {
	t.Helper()
	c, secret, err := h.svc.Create(context.Background(), h.users.Admin, gitlink.CreateInput{Name: "fake", Provider: gitlink.Provider(registerFake(t))})
	if err != nil {
		t.Fatal(err)
	}
	return c, secret
}

// A payload that parses to several events applies them in order in one
// transaction and leaves one processed row per payload.
func TestApplySeveralEvents(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	c, secret := h.fakeConnection(t)
	h.sendFake(t, c, secret, fakeEvents(fakePush("b", "sha-b")))
	h.sendFake(t, c, secret, fakeEvents(fakePush("a", "sha-a"), fakeDelete("b")))
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = 'a' AND head_sha = 'sha-a' AND deleted_at IS NULL`); n != 1 {
		t.Fatalf("branch a rows = %d", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = 'b' AND deleted_at IS NOT NULL`); n != 1 {
		t.Fatalf("deleted branch b rows = %d", n)
	}
	var status, repo string
	if err := h.pool.QueryRow(ctx, `SELECT status, coalesce(repository, '') FROM git_events WHERE connection_id = $1
		ORDER BY received_at DESC, id LIMIT 1`, c.ID).Scan(&status, &repo); err != nil || status != "processed" || repo != "acme/app" {
		t.Fatalf("event = %q %q %v", status, repo, err)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_events WHERE connection_id = $1 AND status = 'processed'`, c.ID); n != 2 {
		t.Fatalf("processed rows = %d, want 2", n)
	}
}

// Events of one payload may belong to different repositories; the log row
// names the first.
func TestSeveralEventsLogFirstRepository(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.fakeConnection(t)
	second := fakePush("x", "sha-x")
	second.RepoID, second.RepoFullName = "2", "acme/other"
	h.sendFake(t, c, secret, fakeEvents(fakePush("a", "sha-a"), second))
	if n := count(t, h.pool, `SELECT count(*) FROM git_events WHERE connection_id = $1 AND status = 'processed' AND repository = 'acme/app'`, c.ID); n != 1 {
		t.Fatalf("log rows naming the first repository = %d", n)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_repositories WHERE connection_id = $1`, c.ID); n != 2 {
		t.Fatalf("repositories = %d, want 2", n)
	}
}

// A payload without events is an error, not a silently processed event.
func TestNoEventsFailsTheEvent(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.fakeConnection(t)
	h.sendFake(t, c, secret, fakeEvents())
	if got := h.eventStatuses(t); !slices.Equal(got, []string{"failed payload has no events"}) {
		t.Fatalf("statuses = %q", got)
	}
}

// A provider without a parser is not accepted; one with a parser is.
func TestCreateConnectionUnknownProvider(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	name := registerFake(t)
	githost.Unregister(name)
	_, _, err := e.svc.Create(ctx, e.users.Admin, gitlink.CreateInput{Name: "x", Provider: gitlink.Provider(name)})
	wantInput(t, err, "provider", kit.ReasonInvalidFormat)
	githost.Register(name, fakeHost{})
	c, _, err := e.svc.Create(ctx, e.users.Admin, gitlink.CreateInput{Name: "x", Provider: gitlink.Provider(name)})
	if err != nil || string(c.Provider) != name {
		t.Fatalf("Create = %+v, %v", c, err)
	}
}

// All events of one payload are one transaction: when a later one fails, the
// earlier ones leave nothing behind, and the event is marked failed.
func TestFailingEventRollsBackEarlierEvents(t *testing.T) {
	h := newHookEnv(t)
	c, secret := h.fakeConnection(t)
	unknown := fakePush("b", "sha-b")
	unknown.Kind = githost.Kind(99)
	h.sendFake(t, c, secret, fakeEvents(fakePush("a", "sha-a"), unknown))
	if got := h.eventStatuses(t); !slices.Equal(got, []string{"failed unknown event kind 99"}) {
		t.Fatalf("statuses = %q", got)
	}
	if n := count(t, h.pool, `SELECT count(*) FROM git_branches WHERE name = 'a'`); n != 0 {
		t.Fatalf("branch a rows = %d, want 0", n)
	}
}

// The fake takes the name of the real Bitbucket parser, which the package's
// tests import: the real one comes back when the test ends.
func TestFakeProviderIsPutBack(t *testing.T) {
	t.Run("fake", func(t *testing.T) {
		registerFake(t)
		if p, _ := githost.Lookup(fakeName); p != (fakeHost{}) {
			t.Fatalf("provider during the test = %T, want the fake", p)
		}
	})
	p, ok := githost.Lookup(fakeName)
	if !ok || p == (fakeHost{}) {
		t.Fatalf("provider after the test = %T, %v, want the real parser", p, ok)
	}
}
