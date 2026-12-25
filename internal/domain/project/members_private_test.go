package project_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/testfx"
)

// assignedIssue adds a live issue of projectID assigned to assignee (nil for
// none), with raw SQL so that private projects need no viewer.
func assignedIssue(t *testing.T, e env, projectID uuid.UUID, number int, assignee *uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO issues
		(project_id, number, title, state_id, creator_id, assignee_id, sort_order, created_at, updated_at)
		VALUES ($1, $2, 't', (SELECT id FROM states WHERE project_id = $1 ORDER BY position LIMIT 1), $3, $4, 0,
			'2025-12-31 00:00:00+00', '2025-12-31 00:00:00+00')
		RETURNING id`,
		projectID, number, e.users.Owner.ID, assignee).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func assigneeOf(t *testing.T, e env, issueID uuid.UUID) *uuid.UUID {
	t.Helper()
	var a *uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `SELECT assignee_id FROM issues WHERE id = $1`, issueID).Scan(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// wantUnassigned checks that issue has no assignee and that its last history
// entry is the removal of from as assignee by actor.
func wantUnassigned(t *testing.T, e env, issueID, from uuid.UUID, actor account.User) {
	t.Helper()
	if a := assigneeOf(t, e, issueID); a != nil {
		t.Fatalf("issue %s assignee = %v, want none", issueID, *a)
	}
	h := e.history(t, issueID)
	if len(h) == 0 {
		t.Fatalf("issue %s has no history", issueID)
	}
	last := h[len(h)-1]
	if last.Action != "update" || changeFields(last) != "assigneeId" || last.ActorID == nil || *last.ActorID != actor.ID {
		t.Fatalf("issue %s history entry = %+v", issueID, last)
	}
	var was uuid.UUID
	if err := json.Unmarshal(last.Changes[0].From, &was); err != nil || was != from || string(last.Changes[0].To) != "null" {
		t.Fatalf("issue %s assignee change = %s → %s", issueID, last.Changes[0].From, last.Changes[0].To)
	}
}

// wantUnassignEvents checks that events are exactly one issue update per
// issue of ids, each clearing from as assignee, by actor.
func wantUnassignEvents(t *testing.T, events []event.Change, projectID, from uuid.UUID, actor account.User, ids ...uuid.UUID) {
	t.Helper()
	var got []uuid.UUID
	for _, c := range events {
		if c.Resource != event.Issue || c.Action != event.Update {
			t.Errorf("unexpected event %s %s %s", c.Resource, c.Action, c.EntityID)
			continue
		}
		got = append(got, c.EntityID)
		ch, ok := c.Diff["assigneeId"]
		if len(c.Diff) != 1 || !ok || ch.To != nil || !slices.Equal(c.ProjectIDs, []uuid.UUID{projectID}) || c.ActorID != actor.ID {
			t.Errorf("event for %s = %+v", c.EntityID, c)
		}
		if s, _ := ch.From.(string); s != from.String() {
			t.Errorf("event for %s: assignee from %v, want %s", c.EntityID, ch.From, from)
		}
		if c.PrevUpdatedAt.IsZero() || !c.PrevUpdatedAt.Before(c.At) {
			t.Errorf("event for %s: PrevUpdatedAt %v, At %v", c.EntityID, c.PrevUpdatedAt, c.At)
		}
	}
	slices.SortFunc(got, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	want := slices.Clone(ids)
	slices.SortFunc(want, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	if !slices.Equal(got, want) {
		t.Fatalf("issue update events for %v, want %v", got, want)
	}
}

func projectMembers(t *testing.T, e env, id uuid.UUID) []uuid.UUID {
	t.Helper()
	ids, err := e.svc.MemberIDs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestPrivateMembership(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, admin, m := e.users.Owner, e.users.Admin, e.users.Member
	o := testfx.AddUser(t, e.pool, owner, account.RoleMember)
	p, err := e.svc.Create(ctx, owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.svc.Create(ctx, owner, project.CreateInput{Key: "TWO", Name: "Other", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(ctx, owner, p.ID, m.ID); err != nil {
		t.Fatal(err)
	}

	// A member adds anyone.
	if err := e.svc.AddMember(ctx, m, p.ID, o.ID); err != nil {
		t.Fatalf("member adds O: %v", err)
	}
	if got := projectMembers(t, e, p.ID); !slices.Equal(got, []uuid.UUID{owner.ID, m.ID, o.ID}) {
		t.Fatalf("members = %v", got)
	}
	// A project the actor cannot see does not exist for them, to join or to
	// add others to.
	if err := e.svc.AddMember(ctx, o, p2.ID, o.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("O joins P2: %v, want not found", err)
	}
	if err := e.svc.AddMember(ctx, o, p2.ID, m.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("O adds M to P2: %v, want not found", err)
	}
	if err := e.svc.RemoveMember(ctx, o, p2.ID, owner.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("O removes Owner from P2: %v, want not found", err)
	}
	// Admins join any project.
	if err := e.svc.AddMember(ctx, admin, p.ID, admin.ID); err != nil {
		t.Fatalf("admin joins: %v", err)
	}
	// Only admins remove others.
	if err := e.svc.RemoveMember(ctx, m, p.ID, admin.ID); !errors.Is(err, kit.ErrForbidden) {
		t.Fatalf("M removes Admin: %v, want forbidden", err)
	}
	if err := e.svc.RemoveMember(ctx, m, p.ID, o.ID); !errors.Is(err, kit.ErrForbidden) {
		t.Fatalf("M removes O: %v, want forbidden", err)
	}
	for _, u := range []uuid.UUID{o.ID, owner.ID} {
		if err := e.svc.RemoveMember(ctx, admin, p.ID, u); err != nil {
			t.Fatalf("admin removes %s: %v", u, err)
		}
	}
	if err := e.svc.RemoveMember(ctx, admin, p.ID, admin.ID); err != nil {
		t.Fatalf("admin leaves: %v", err)
	}
	if got := projectMembers(t, e, p.ID); !slices.Equal(got, []uuid.UUID{m.ID}) {
		t.Fatalf("members = %v, want only M", got)
	}
	// The last member leaves; the project stays in view of the admins only.
	if err := e.svc.RemoveMember(ctx, m, p.ID, m.ID); err != nil {
		t.Fatalf("last member leaves: %v", err)
	}
	if got := projectMembers(t, e, p.ID); len(got) != 0 {
		t.Fatalf("members = %v, want none", got)
	}
	if _, err := e.svc.Get(as(admin), p.ID.String()); err != nil {
		t.Fatalf("admin Get after the last member left: %v", err)
	}
	if _, err := e.svc.Get(as(m), p.ID.String()); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("former member Get: %v, want not found", err)
	}
	h := e.history(t, p.ID)
	if last := h[len(h)-1]; changeFields(last) != "members" || last.ActorID == nil || *last.ActorID != m.ID {
		t.Fatalf("history entry = %+v", last)
	}
}

func TestRemoveMemberUnassigns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, admin, m := e.users.Owner, e.users.Admin, e.users.Member
	o := testfx.AddUser(t, e.pool, owner, account.RoleMember)
	p, err := e.svc.Create(ctx, owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []uuid.UUID{o.ID, m.ID} {
		if err := e.svc.AddMember(ctx, admin, p.ID, u); err != nil {
			t.Fatal(err)
		}
	}
	i1 := assignedIssue(t, e, p.ID, 1, &o.ID)
	i2 := assignedIssue(t, e, p.ID, 2, &o.ID)
	kept := assignedIssue(t, e, p.ID, 3, &m.ID)
	// O stays assigned in a workspace project.
	w := e.create(t, "WRK")
	inW := assignedIssue(t, e, w.ID, 1, &o.ID)
	rec := recorded(t, e)

	if err := e.svc.RemoveMember(ctx, admin, p.ID, o.ID); err != nil {
		t.Fatal(err)
	}
	wantUnassigned(t, e, i1, o.ID, admin)
	wantUnassigned(t, e, i2, o.ID, admin)
	for _, id := range []uuid.UUID{kept, inW} {
		if a := assigneeOf(t, e, id); a == nil {
			t.Fatalf("issue %s lost its assignee", id)
		}
	}
	wantUnassignEvents(t, rec.Events(t), p.ID, o.ID, admin, i1, i2)

	// Leaving unassigns too, by the one who leaves.
	if _, err := e.pool.Exec(ctx, `TRUNCATE test_events`); err != nil {
		t.Fatal(err)
	}
	mine := assignedIssue(t, e, p.ID, 4, &m.ID)
	if err := e.svc.RemoveMember(ctx, m, p.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	wantUnassigned(t, e, kept, m.ID, m)
	wantUnassigned(t, e, mine, m.ID, m)
	wantUnassignEvents(t, rec.Events(t), p.ID, m.ID, m, kept, mine)

	// Leaving a workspace project unassigns no one.
	if err := e.svc.AddMember(ctx, admin, w.ID, o.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemoveMember(ctx, o, w.ID, o.ID); err != nil {
		t.Fatal(err)
	}
	if a := assigneeOf(t, e, inW); a == nil || *a != o.ID {
		t.Fatalf("workspace issue assignee = %v, want O", a)
	}
}

func TestMakePrivateUnassigns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, admin, m := e.users.Owner, e.users.Admin, e.users.Member
	o := testfx.AddUser(t, e.pool, owner, account.RoleMember)
	w, err := e.svc.Create(ctx, owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(ctx, owner, w.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	lost := assignedIssue(t, e, w.ID, 1, &o.ID)
	kept := assignedIssue(t, e, w.ID, 2, &m.ID)
	// The Admin is not a member yet and still sees it: not unassigned.
	adminIssue := assignedIssue(t, e, w.ID, 3, &admin.ID)
	rec := recorded(t, e)

	if _, err := e.svc.Update(ctx, admin, w.ID, project.UpdateInput{Visibility: ptr("private")}); err != nil {
		t.Fatal(err)
	}
	wantUnassigned(t, e, lost, o.ID, admin)
	for _, id := range []uuid.UUID{kept, adminIssue} {
		if a := assigneeOf(t, e, id); a == nil {
			t.Fatalf("issue %s lost its assignee", id)
		}
	}
	wantUnassignEvents(t, rec.Events(t), w.ID, o.ID, admin, lost)

	// Back to workspace and private again: nothing left to unassign.
	if _, err := e.svc.Update(ctx, admin, w.ID, project.UpdateInput{Visibility: ptr("workspace")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `TRUNCATE test_events`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, admin, w.ID, project.UpdateInput{Visibility: ptr("private")}); err != nil {
		t.Fatal(err)
	}
	if got := rec.Events(t); len(got) != 0 {
		t.Fatalf("events = %v, want none", got)
	}
}

// memberChange returns the members change of entry h.
func memberChange(t *testing.T, h audit.Entry) (from, to []uuid.UUID) {
	t.Helper()
	for _, c := range h.Changes {
		if c.Field == "members" {
			if err := json.Unmarshal(c.From, &from); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(c.To, &to); err != nil {
				t.Fatal(err)
			}
			return from, to
		}
	}
	t.Fatalf("no members change in %+v", h)
	return nil, nil
}
