package live_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/testdb"
)

// fakeAccess is an AccessSource whose snapshot a test changes; set replaces
// it whole, so that snapshots handed out before stay as they were.
type fakeAccess struct {
	mu    sync.Mutex
	snap  access.Snapshot
	err   error
	loads int
}

func (f *fakeAccess) Snapshot(context.Context) (access.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	return f.snap, f.err
}

func (f *fakeAccess) set(s access.Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = s
}

func (f *fakeAccess) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// snapOf builds a snapshot from the admins and the members of each private
// project.
func snapOf(admins []uuid.UUID, private map[uuid.UUID][]uuid.UUID) access.Snapshot {
	s := access.Snapshot{Private: map[uuid.UUID]map[uuid.UUID]bool{}, Admins: map[uuid.UUID]bool{}}
	for _, a := range admins {
		s.Admins[a] = true
	}
	for p, ms := range private {
		s.Private[p] = map[uuid.UUID]bool{}
		for _, m := range ms {
			s.Private[p][m] = true
		}
	}
	return s
}

func issueIn(projects ...uuid.UUID) live.Event {
	return live.Event{Kind: live.KindIssue, Action: "update", ID: uuid.New(), ProjectIDs: projects}
}

func accessEvent() live.Event { return live.Event{Kind: live.KindAccess} }

// silent checks that s gets nothing for a short while.
func silent(t *testing.T, s *live.Sub, who string) {
	t.Helper()
	select {
	case env, ok := <-s.C:
		if ok {
			t.Errorf("%s got seq %d %s %s", who, env.Seq, env.Event.Kind, env.Data)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

func wireProjects(t *testing.T, env live.Envelope) []string {
	t.Helper()
	var m struct {
		ProjectIDs []string `json:"projectIds"`
		ActorName  string   `json:"actorName"`
	}
	if err := json.Unmarshal(env.Data, &m); err != nil {
		t.Fatalf("data %s: %v", env.Data, err)
	}
	return m.ProjectIDs
}

func TestHubFiltersPrivateEvents(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p, w := uuid.New(), uuid.New()
	m, o, admin := uuid.New(), uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf([]uuid.UUID{admin}, map[uuid.UUID][]uuid.UUID{p: {m}})}
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, src))
	sm := subscribe(t, h.Hub, m, "")
	so := subscribe(t, h.Hub, o, "")
	sa := subscribe(t, h.Hub, admin, "")

	private, workspace, lbl := issueIn(p), issueIn(w), label()
	publish(t, pool, private, workspace, lbl)

	for who, s := range map[string]*live.Sub{"member": sm, "admin": sa} {
		for i, want := range []live.Event{private, workspace, lbl} {
			if got := next(t, s); got.Seq != uint64(i+1) || got.Event.ID != want.ID {
				t.Errorf("%s event %d = seq %d %s, want %s", who, i, got.Seq, got.Event.ID, want.ID)
			}
		}
	}
	for i, want := range []live.Event{workspace, lbl} {
		if got := next(t, so); got.Seq != uint64(i+2) || got.Event.ID != want.ID {
			t.Errorf("other event %d = seq %d %s, want %s", i, got.Seq, got.Event.ID, want.ID)
		}
	}
	silent(t, so, "other")

	// Resuming applies the same rule.
	h.waitSeq(t, 3)
	after := h.Epoch() + ":0"
	if r := subscribe(t, h.Hub, m, after); r.Reset || fmt.Sprint(seqs(r.Replay)) != "[1 2 3]" {
		t.Errorf("member replay: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
	if r := subscribe(t, h.Hub, o, after); r.Reset || fmt.Sprint(seqs(r.Replay)) != "[2 3]" {
		t.Errorf("other replay: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
}

func TestHubStripsHiddenProjectIDs(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p, w := uuid.New(), uuid.New()
	m, o := uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf(nil, map[uuid.UUID][]uuid.UUID{p: {m}})}
	names := fakeNames{m: map[uuid.UUID]string{m: "Mia"}}
	h := start(t, live.NewHub(connector(dbURL), names, quiet, src))
	sm := subscribe(t, h.Hub, m, "")
	so := subscribe(t, h.Hub, o, "")

	move := issueIn(p, w)
	move.ActorID = &m
	publish(t, pool, move)

	got := next(t, sm)
	if !slices.Equal(got.Event.ProjectIDs, []uuid.UUID{p, w}) ||
		fmt.Sprint(wireProjects(t, got)) != fmt.Sprint([]string{p.String(), w.String()}) {
		t.Errorf("member got projects %v, data %s", got.Event.ProjectIDs, got.Data)
	}
	got = next(t, so)
	if got.Seq != 1 || got.Event.ID != move.ID || !slices.Equal(got.Event.ProjectIDs, []uuid.UUID{w}) {
		t.Errorf("other got seq %d %+v", got.Seq, got.Event)
	}
	var data map[string]any
	if err := json.Unmarshal(got.Data, &data); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(data["projectIds"]) != fmt.Sprint([]any{w.String()}) || data["id"] != move.ID.String() ||
		data["actorName"] != "Mia" || data["kind"] != "issue" {
		t.Errorf("other got data %s", got.Data)
	}

	// The replay strips the same ids.
	h.waitSeq(t, 1)
	r := subscribe(t, h.Hub, o, h.Epoch()+":0")
	if len(r.Replay) != 1 || fmt.Sprint(wireProjects(t, r.Replay[0])) != fmt.Sprint([]string{w.String()}) {
		t.Errorf("other replay = %v", r.Replay)
	}
}

func TestHubResetsOnAccessChange(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p := uuid.New()
	m, o, admin2 := uuid.New(), uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf([]uuid.UUID{admin2}, map[uuid.UUID][]uuid.UUID{p: {m}})}
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, src))
	sm := subscribe(t, h.Hub, m, "")
	so := subscribe(t, h.Hub, o, "")
	sa := subscribe(t, h.Hub, admin2, "")

	// O joins P.
	src.set(snapOf([]uuid.UUID{admin2}, map[uuid.UUID][]uuid.UUID{p: {m, o}}))
	publish(t, pool, accessEvent())
	if got := next(t, so); got.Event.Kind != live.KindReset || got.Seq != 1 {
		t.Fatalf("other got seq %d %s, want a reset at 1", got.Seq, got.Event.Kind)
	}
	ev := issueIn(p)
	publish(t, pool, ev)
	for who, s := range map[string]*live.Sub{"member": sm, "other": so, "admin": sa} {
		// The access event is not forwarded: the next is the issue.
		if got := next(t, s); got.Seq != 2 || got.Event.ID != ev.ID {
			t.Errorf("%s got seq %d %s, want the issue at 2", who, got.Seq, got.Event.Kind)
		}
	}

	// Admin2 becomes a member: P is hidden from them now.
	src.set(snapOf(nil, map[uuid.UUID][]uuid.UUID{p: {m, o}}))
	publish(t, pool, accessEvent())
	if got := next(t, sa); got.Event.Kind != live.KindReset || got.Seq != 3 {
		t.Fatalf("demoted admin got seq %d %s, want a reset at 3", got.Seq, got.Event.Kind)
	}
	publish(t, pool, issueIn(p))
	silent(t, sa, "demoted admin")
	for who, s := range map[string]*live.Sub{"member": sm, "other": so} {
		if got := next(t, s); got.Seq != 4 || got.Event.Kind != live.KindIssue {
			t.Errorf("%s got seq %d %s, want the issue at 4", who, got.Seq, got.Event.Kind)
		}
	}

	// Resuming across a change of what the user sees needs a reload; for
	// others the replay goes on.
	h.waitSeq(t, 4)
	if r := subscribe(t, h.Hub, o, h.Epoch()+":0"); !r.Reset || len(r.Replay) != 0 {
		t.Errorf("other resumes from before joining: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
	if r := subscribe(t, h.Hub, admin2, h.Epoch()+":2"); !r.Reset || len(r.Replay) != 0 {
		t.Errorf("admin resumes from before the demotion: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
	if r := subscribe(t, h.Hub, m, h.Epoch()+":0"); r.Reset || fmt.Sprint(seqs(r.Replay)) != "[2 4]" {
		t.Errorf("member resumes: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
	if r := subscribe(t, h.Hub, o, h.Epoch()+":1"); r.Reset || fmt.Sprint(seqs(r.Replay)) != "[2 4]" {
		t.Errorf("other resumes from its reset: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
}

// TestHubDeletedPrivateProject checks that the events of a private project's
// delete, sent before the access event of the same transaction, are judged
// by the members the project had, and that they are not replayed later,
// when the hub no longer knows the project.
func TestHubDeletedPrivateProject(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p := uuid.New()
	m, o := uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf(nil, map[uuid.UUID][]uuid.UUID{p: {m}})}
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, src))
	sm := subscribe(t, h.Hub, m, "")
	so := subscribe(t, h.Hub, o, "")

	src.set(snapOf(nil, nil))
	removed := live.Event{Kind: live.KindIssue, Action: "remove", ID: uuid.New(), ProjectIDs: []uuid.UUID{p}}
	gone := live.Event{Kind: live.KindProject, Action: "remove", ID: p, ProjectIDs: []uuid.UUID{p}}
	publish(t, pool, removed, gone, accessEvent())

	for i, id := range []uuid.UUID{removed.ID, p} {
		if got := next(t, sm); got.Seq != uint64(i+1) || got.Event.ID != id {
			t.Errorf("member event %d = seq %d %s %s", i, got.Seq, got.Event.Kind, got.Event.ID)
		}
	}
	if got := next(t, so); got.Event.Kind != live.KindReset || got.Seq != 3 {
		t.Errorf("other got seq %d %s, want only a reset at 3", got.Seq, got.Event.Kind)
	}
	silent(t, so, "other")
	h.waitSeq(t, 3)
	if r := subscribe(t, h.Hub, o, h.Epoch()+":0"); !r.Reset || len(r.Replay) != 0 {
		t.Errorf("other resumes: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
}

// TestHubAccessReloadFails checks that the hub fails closed while it cannot
// read who sees what: after a private project is created and the read
// fails, only admins get events of projects; once a read works again every
// stream reloads and delivery goes by the new rule.
func TestHubAccessReloadFails(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p, w := uuid.New(), uuid.New()
	m, o, admin := uuid.New(), uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf([]uuid.UUID{admin}, nil)}
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, src))
	sm := subscribe(t, h.Hub, m, "")
	so := subscribe(t, h.Hub, o, "")
	sa := subscribe(t, h.Hub, admin, "")
	subs := map[string]*live.Sub{"member": sm, "other": so, "admin": sa}

	// P is created private with M as its member; the read fails.
	src.set(snapOf([]uuid.UUID{admin}, map[uuid.UUID][]uuid.UUID{p: {m}}))
	src.fail(errors.New("database busy"))
	created := live.Event{Kind: live.KindProject, Action: "create", ID: p, ProjectIDs: []uuid.UUID{p}}
	publish(t, pool, accessEvent(), created)
	for who, s := range subs {
		if got := next(t, s); got.Event.Kind != live.KindReset || got.Seq != 1 {
			t.Errorf("%s got seq %d %s, want a reset at 1", who, got.Seq, got.Event.Kind)
		}
	}
	if got := next(t, sa); got.Event.ID != p {
		t.Errorf("admin got seq %d %s, want the project", got.Seq, got.Event.Kind)
	}
	// Still failing: project events reach the admin only, others as before.
	inW, lbl := issueIn(w), label()
	publish(t, pool, issueIn(p), inW, lbl)
	for _, want := range []string{"issue", "issue", "label"} {
		if got := next(t, sa); string(got.Event.Kind) != want {
			t.Errorf("admin got seq %d %s, want %s", got.Seq, got.Event.Kind, want)
		}
	}
	for who, s := range map[string]*live.Sub{"member": sm, "other": so} {
		if got := next(t, s); got.Event.ID != lbl.ID {
			t.Errorf("%s got seq %d %s, want only the label", who, got.Seq, got.Event.Kind)
		}
		silent(t, s, who)
	}

	// The read works again: everyone reloads, then P goes to M and admins.
	src.fail(nil)
	ev := issueIn(p)
	publish(t, pool, ev, inW)
	for who, s := range subs {
		if got := next(t, s); got.Event.Kind != live.KindReset {
			t.Fatalf("%s got seq %d %s, want a reset", who, got.Seq, got.Event.Kind)
		}
	}
	for who, s := range map[string]*live.Sub{"member": sm, "admin": sa} {
		if got := next(t, s); got.Event.ID != ev.ID {
			t.Errorf("%s got seq %d %s, want the issue of P", who, got.Seq, got.Event.Kind)
		}
	}
	for who, s := range subs {
		if got := next(t, s); got.Event.ID != inW.ID {
			t.Errorf("%s got seq %d %s, want the issue of W", who, got.Seq, got.Event.Kind)
		}
	}
	silent(t, so, "other")
}

// TestHubResetReloadsAccess checks that a reset sent through the database,
// such as the one an import sends, reloads who sees what too.
func TestHubResetReloadsAccess(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p := uuid.New()
	m, o := uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf(nil, nil)}
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, src))
	so := subscribe(t, h.Hub, o, "")

	src.set(snapOf(nil, map[uuid.UUID][]uuid.UUID{p: {m}}))
	publish(t, pool, live.Event{Kind: live.KindReset})
	if got := next(t, so); got.Event.Kind != live.KindReset {
		t.Fatalf("other got %s, want a reset", got.Event.Kind)
	}
	publish(t, pool, issueIn(p))
	silent(t, so, "other")
}

// TestHubListenLoadsAccess checks that the snapshot is read every time the
// hub starts listening, before the reset it sends then.
func TestHubListenLoadsAccess(t *testing.T) {
	dbURL, pool := testdb.New(t)
	p := uuid.New()
	m, o := uuid.New(), uuid.New()
	src := &fakeAccess{snap: snapOf(nil, nil)}
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, src))
	so := subscribe(t, h.Hub, o, "")

	src.set(snapOf(nil, map[uuid.UUID][]uuid.UUID{p: {m}}))
	terminate(t, pool)
	if got := next(t, so); got.Event.Kind != live.KindReset {
		t.Fatalf("other got %s, want a reset", got.Event.Kind)
	}
	h.waitReady(t)
	publish(t, pool, issueIn(p))
	silent(t, so, "other")
}

// noPrivate is an AccessSource without private projects: every event goes
// to everyone it is meant for.
type noPrivate struct{}

func (noPrivate) Snapshot(context.Context) (access.Snapshot, error) { return snapOf(nil, nil), nil }

func TestNewHubNeedsAccess(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewHub without an AccessSource: want a panic")
		}
	}()
	live.NewHub(noDB, fakeNames{}, quiet, nil)
}
