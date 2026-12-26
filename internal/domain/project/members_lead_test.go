package project_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

// ledMilestone adds a milestone of projectID led by lead, with raw SQL so
// that private projects need no viewer.
func ledMilestone(t *testing.T, e env, projectID uuid.UUID, name string, lead uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO milestones
		(project_id, name, lead_id, sort_order, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, 0, $4, '2025-12-31 00:00:00+00', '2025-12-31 00:00:00+00') RETURNING id`,
		projectID, name, lead, e.users.Owner.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func leadOf(t *testing.T, e env, milestoneID uuid.UUID) *uuid.UUID {
	t.Helper()
	var l *uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `SELECT lead_id FROM milestones WHERE id = $1`, milestoneID).Scan(&l); err != nil {
		t.Fatal(err)
	}
	return l
}

// wantLeadCleared checks that the milestone has no lead and that its last
// history entry is the removal of from as lead by actor.
func wantLeadCleared(t *testing.T, e env, milestoneID, from uuid.UUID, actor account.User) {
	t.Helper()
	if l := leadOf(t, e, milestoneID); l != nil {
		t.Fatalf("milestone %s lead = %v, want none", milestoneID, *l)
	}
	h := e.history(t, milestoneID)
	if len(h) == 0 {
		t.Fatalf("milestone %s has no history", milestoneID)
	}
	last := h[len(h)-1]
	if last.Action != "update" || changeFields(last) != "leadId" || last.ActorID == nil || *last.ActorID != actor.ID {
		t.Fatalf("milestone %s history entry = %+v", milestoneID, last)
	}
	var was uuid.UUID
	if err := json.Unmarshal(last.Changes[0].From, &was); err != nil || was != from || string(last.Changes[0].To) != "null" {
		t.Fatalf("milestone %s lead change = %s → %s", milestoneID, last.Changes[0].From, last.Changes[0].To)
	}
}

// wantLeadEvents checks that the milestone events among events are exactly
// one update per milestone of ids, each clearing from as lead, by actor.
func wantLeadEvents(t *testing.T, events []event.Change, projectID, from uuid.UUID, actor account.User, ids ...uuid.UUID) {
	t.Helper()
	var got []uuid.UUID
	for _, c := range events {
		if c.Resource != event.Milestone {
			continue
		}
		got = append(got, c.EntityID)
		ch, ok := c.Diff["leadId"]
		if c.Action != event.Update || len(c.Diff) != 1 || !ok || ch.To != nil ||
			!slices.Equal(c.ProjectIDs, []uuid.UUID{projectID}) || c.ActorID != actor.ID {
			t.Errorf("event for %s = %+v", c.EntityID, c)
		}
		if s, _ := ch.From.(string); s != from.String() {
			t.Errorf("event for %s: lead from %v, want %s", c.EntityID, ch.From, from)
		}
		if c.PrevUpdatedAt.IsZero() || !c.PrevUpdatedAt.Before(c.At) {
			t.Errorf("event for %s: PrevUpdatedAt %v, At %v", c.EntityID, c.PrevUpdatedAt, c.At)
		}
	}
	slices.SortFunc(got, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	want := slices.Clone(ids)
	slices.SortFunc(want, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	if !slices.Equal(got, want) {
		t.Fatalf("milestone update events for %v, want %v", got, want)
	}
}

func TestRemoveMemberClearsLead(t *testing.T) {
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
	byO := ledMilestone(t, e, p.ID, "by O", o.ID)
	byM := ledMilestone(t, e, p.ID, "by M", m.ID)
	// O keeps leading in a workspace project.
	w := e.create(t, "WRK")
	inW := ledMilestone(t, e, w.ID, "open", o.ID)

	impact, err := access.Impact(ctx, q.New(e.pool), p.ID, access.Private, &o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if impact.Milestones != 1 {
		t.Errorf("impact = %+v, want 1 milestone", impact)
	}
	rec := recorded(t, e)

	if err := e.svc.RemoveMember(ctx, admin, p.ID, o.ID); err != nil {
		t.Fatal(err)
	}
	wantLeadCleared(t, e, byO, o.ID, admin)
	for _, id := range []uuid.UUID{byM, inW} {
		if l := leadOf(t, e, id); l == nil {
			t.Fatalf("milestone %s lost its lead", id)
		}
	}
	wantLeadEvents(t, rec.Events(t), p.ID, o.ID, admin, byO)
}

func TestMakePrivateClearsLead(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, admin := e.users.Owner, e.users.Admin
	o := testfx.AddUser(t, e.pool, owner, account.RoleMember)
	w, err := e.svc.Create(ctx, owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(ctx, owner, w.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	lost := ledMilestone(t, e, w.ID, "lost", o.ID)
	byMember := ledMilestone(t, e, w.ID, "by member", e.users.Member.ID)
	// The Admin who makes it private is added as a member and keeps the lead.
	byActor := ledMilestone(t, e, w.ID, "by actor", admin.ID)
	rec := recorded(t, e)

	if _, err := e.svc.Update(ctx, admin, w.ID, project.UpdateInput{Visibility: ptr("private")}); err != nil {
		t.Fatal(err)
	}
	wantLeadCleared(t, e, lost, o.ID, admin)
	for _, id := range []uuid.UUID{byMember, byActor} {
		if l := leadOf(t, e, id); l == nil {
			t.Fatalf("milestone %s lost its lead", id)
		}
	}
	wantLeadEvents(t, rec.Events(t), w.ID, o.ID, admin, lost)
}
