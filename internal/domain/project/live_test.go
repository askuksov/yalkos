package project_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/live/livetest"
)

// liveEnv is env whose service publishes live events, with a listener.
func liveEnv(t *testing.T) (env, *livetest.Listener) {
	t.Helper()
	e := newEnv(t)
	e.svc.SetLive(live.NewPublisher(time.Now))
	return e, livetest.Listen(t, e.pool)
}

// describe writes events as "kind action id" for comparison.
func describe(es []live.Event) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = fmt.Sprintf("%s %s %s", e.Kind, e.Action, e.ID)
	}
	return out
}

// wantEvents checks the events, that each names project p and is by actor
// through the command line (no request origin in a test).
func wantEvents(t *testing.T, got []live.Event, p uuid.UUID, actor account.User, want ...string) {
	t.Helper()
	if d := describe(got); !slices.Equal(d, want) {
		t.Fatalf("events = %q, want %q", d, want)
	}
	for _, e := range got {
		if !slices.Equal(e.ProjectIDs, []uuid.UUID{p}) || e.ActorID == nil || *e.ActorID != actor.ID || e.Via != "cli" {
			t.Errorf("event %s %s: projects %v, actor %v, via %q", e.Kind, e.Action, e.ProjectIDs, e.ActorID, e.Via)
		}
	}
}

func TestStateChangesPublish(t *testing.T) {
	e, l := liveEnv(t)
	ctx := context.Background()
	p := e.create(t, "YLK")
	l.Take(t)

	st, err := e.svc.CreateState(ctx, e.users.Admin, p.ID, project.StateInput{Name: "Review", Type: project.Started, Color: "#112233"})
	if err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, "state create "+st.ID.String())

	if _, err := e.svc.UpdateState(ctx, e.users.Admin, st.ID, project.StatePatch{Name: ptr("Code review")}); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, "state update "+st.ID.String())

	// Nothing changes: nothing is sent.
	if _, err := e.svc.UpdateState(ctx, e.users.Admin, st.ID, project.StatePatch{Name: ptr("Code review")}); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin)

	states, err := e.svc.States(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The new state (last) moves to the front: every state changes position.
	ids := []uuid.UUID{st.ID}
	var want []string
	want = append(want, "state update "+st.ID.String())
	for _, s := range states {
		if s.ID != st.ID {
			ids = append(ids, s.ID)
			want = append(want, "state update "+s.ID.String())
		}
	}
	if _, err := e.svc.ReorderStates(ctx, e.users.Admin, p.ID, ids); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, want...)

	if err := e.svc.DeleteState(ctx, e.users.Admin, st.ID, nil); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, "state remove "+st.ID.String())

	// A refused change sends nothing.
	if err := e.svc.DeleteState(ctx, e.users.Admin, states[1].ID, nil); err == nil {
		t.Fatal("deleting the default state: want an error")
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin)
}

func TestProjectChangesPublish(t *testing.T) {
	e, l := liveEnv(t)
	ctx := context.Background()
	p, err := e.svc.Create(ctx, e.users.Admin, project.CreateInput{Key: "YLK", Name: "Yalkos"})
	if err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, "project create "+p.ID.String())

	if _, err := e.svc.Update(ctx, e.users.Admin, p.ID, project.UpdateInput{Name: ptr("Renamed")}); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, "project update "+p.ID.String())

	// The member joins; joining again changes nothing.
	for range 2 {
		if err := e.svc.AddMember(ctx, e.users.Member, p.ID, e.users.Member.ID); err != nil {
			t.Fatal(err)
		}
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Member, "project update "+p.ID.String())
	if err := e.svc.RemoveMember(ctx, e.users.Member, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Member, "project update "+p.ID.String())

	for range 2 {
		if _, err := e.svc.SetArchived(ctx, e.users.Admin, p.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Admin, "project update "+p.ID.String())

	if err := e.svc.Delete(ctx, e.users.Owner, p.ID, "nope"); err == nil {
		t.Fatal("Delete with a wrong key: want an error")
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Owner)
	if err := e.svc.Delete(ctx, e.users.Owner, p.ID, "YLK"); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, l.Take(t), p.ID, e.users.Owner, "project remove "+p.ID.String())
}

// Without a publisher nothing is sent.
func TestNoPublisherSilent(t *testing.T) {
	e := newEnv(t)
	l := livetest.Listen(t, e.pool)
	p := e.create(t, "YLK")
	if _, err := e.svc.CreateState(context.Background(), e.users.Admin, p.ID, project.StateInput{Name: "Review", Type: project.Started, Color: "#112233"}); err != nil {
		t.Fatal(err)
	}
	if got := l.Take(t); len(got) != 0 {
		t.Fatalf("events = %q, want none", describe(got))
	}
}
