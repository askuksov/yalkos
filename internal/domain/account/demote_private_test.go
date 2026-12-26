package account_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/event/eventtest"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

func TestDemoteUnassigns(t *testing.T) {
	pool, users, clock := testfx.New(t)
	ctx := context.Background()
	owner, admin := users.Owner, users.Admin
	projects := project.New(pool, clock)
	rec := eventtest.NewRecorder(t, pool)
	projects.SetEmitter(rec)
	svc := account.New(pool, clock, "http://yalkos.test")
	svc.SetDemotionHook(projects.UnassignDemoted)
	notified := 0
	svc.SetAccessNotifier(func(context.Context, *q.Queries) error {
		notified++
		return nil
	})
	// The access change is reported before the issue updates of the demotion,
	// so live updates are judged by the new access.
	rec.Probe = func(context.Context, pgx.Tx, event.Change) error {
		if notified == 0 {
			return errors.New("issue event before the access notification")
		}
		return nil
	}

	p, err := projects.Create(ctx, owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	// The Admin is a member of P2 and keeps its issue.
	p2, err := projects.Create(ctx, admin, project.CreateInput{Key: "TWO", Name: "Theirs", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := projects.Create(ctx, owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	insert := func(projectID uuid.UUID) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO issues
			(project_id, number, title, state_id, creator_id, assignee_id, sort_order, created_at, updated_at)
			VALUES ($1, 1, 't', (SELECT id FROM states WHERE project_id = $1 ORDER BY position LIMIT 1), $2, $2, 0,
				'2025-12-31 00:00:00+00', '2025-12-31 00:00:00+00')
			RETURNING id`, projectID, admin.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	lost, inP2, inW := insert(p.ID), insert(p2.ID), insert(w.ID)

	if err := svc.UpdateMemberRole(ctx, owner, admin.ID, account.RoleMember); err != nil {
		t.Fatal(err)
	}
	assignee := func(id uuid.UUID) *uuid.UUID {
		var a *uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT assignee_id FROM issues WHERE id = $1`, id).Scan(&a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := assignee(lost); a != nil {
		t.Fatalf("issue of P assignee = %v, want none", *a)
	}
	for _, id := range []uuid.UUID{inP2, inW} {
		if a := assignee(id); a == nil || *a != admin.ID {
			t.Fatalf("issue %s assignee = %v, want the former Admin", id, a)
		}
	}
	first := 250
	h, err := audit.New(pool).List(ctx, lost, page.Args{First: &first})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Items) != 1 || h.Items[0].Action != "update" || h.Items[0].ActorID == nil || *h.Items[0].ActorID != owner.ID ||
		len(h.Items[0].Changes) != 1 || h.Items[0].Changes[0].Field != "assigneeId" {
		t.Fatalf("history = %+v", h.Items)
	}
	events := rec.Events(t)
	if len(events) != 1 || events[0].Resource != event.Issue || events[0].Action != event.Update ||
		events[0].EntityID != lost || events[0].ActorID != owner.ID || !events[0].PrevUpdatedAt.Before(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("events = %+v", events)
	}
	if ch, ok := events[0].Diff["assigneeId"]; !ok || len(events[0].Diff) != 1 || ch.To != nil {
		t.Fatalf("event diff = %+v", events[0].Diff)
	}
	if notified != 1 {
		t.Fatalf("notifier called %d times, want 1", notified)
	}

	// A promotion changes what the user sees too; it unassigns no one.
	if err := svc.UpdateMemberRole(ctx, owner, admin.ID, account.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if notified != 2 || len(rec.Events(t)) != 1 {
		t.Fatalf("after promotion: notifier %d, events %d", notified, len(rec.Events(t)))
	}
}

// An Admin who leads a milestone of a private project they are not in, and
// is assigned to nothing, loses the lead when demoted to Member.
func TestDemoteClearsLeadOnly(t *testing.T) {
	pool, users, clock := testfx.New(t)
	ctx := context.Background()
	owner, admin := users.Owner, users.Admin
	projects := project.New(pool, clock)
	rec := eventtest.NewRecorder(t, pool)
	projects.SetEmitter(rec)
	svc := account.New(pool, clock, "http://yalkos.test")
	svc.SetDemotionHook(projects.UnassignDemoted)
	notified := 0
	svc.SetAccessNotifier(func(context.Context, *q.Queries) error {
		notified++
		return nil
	})
	rec.Probe = func(context.Context, pgx.Tx, event.Change) error {
		if notified == 0 {
			return errors.New("milestone event before the access notification")
		}
		return nil
	}
	p, err := projects.Create(ctx, owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	var m uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO milestones (project_id, name, lead_id, sort_order, created_at, updated_at)
		VALUES ($1, 'm', $2, 0, '2025-12-31 00:00:00+00', '2025-12-31 00:00:00+00') RETURNING id`, p.ID, admin.ID).Scan(&m); err != nil {
		t.Fatal(err)
	}

	if err := svc.UpdateMemberRole(ctx, owner, admin.ID, account.RoleMember); err != nil {
		t.Fatal(err)
	}
	var lead *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT lead_id FROM milestones WHERE id = $1`, m).Scan(&lead); err != nil {
		t.Fatal(err)
	}
	if lead != nil {
		t.Fatalf("milestone lead = %v, want none", *lead)
	}
	events := rec.Events(t)
	if len(events) != 1 || events[0].Resource != event.Milestone || events[0].Action != event.Update ||
		events[0].EntityID != m || events[0].ActorID != owner.ID {
		t.Fatalf("events = %+v", events)
	}
	if ch, ok := events[0].Diff["leadId"]; !ok || len(events[0].Diff) != 1 || ch.To != nil {
		t.Fatalf("event diff = %+v", events[0].Diff)
	}
}
