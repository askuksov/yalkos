package webhook_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/store/q"
)

// diffBuilder puts the sorted diff keys of the change it builds into data, so
// a delivery shows which form of the change its payload was built from.
type diffBuilder struct{}

func (diffBuilder) Build(_ context.Context, _ *q.Queries, c event.Change) (webhook.Built, error) {
	keys := make([]string, 0, len(c.Diff))
	for k := range c.Diff {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	d, err := json.Marshal(keys)
	return webhook.Built{Type: "Issue", Data: d, Actor: json.RawMessage(`{}`)}, err
}

func (diffBuilder) Actor(context.Context, *q.Queries, uuid.UUID) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// privateEnv has a workspace project W, a private project P and webhooks A
// (workspace-wide), B (scoped to P) and C (scoped to W), all for issues and labels.
type privateEnv struct {
	emitEnv
	w, p    project.Project
	a, b, c webhook.Webhook
}

func newPrivateEnv(t *testing.T) privateEnv {
	t.Helper()
	e := newEmitEnv(t)
	client, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	o := e.opts
	o.Builder, o.Queue = diffBuilder{}, client
	e.svc = webhook.New(e.pool, o)
	p, err := e.projects.Create(context.Background(), e.users.Admin, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	pe := privateEnv{emitEnv: e, w: e.project(t, "WRK"), p: p}
	res := []event.Resource{event.Issue, event.Label}
	pe.a = e.create(t, webhook.CreateInput{Enabled: true, Resources: res})
	pe.b = e.create(t, webhook.CreateInput{Enabled: true, Resources: res, ProjectID: &p.ID})
	pe.c = e.create(t, webhook.CreateInput{Enabled: true, Resources: res, ProjectID: &pe.w.ID})
	return pe
}

// deliveredData maps each webhook with a delivery of the entity to the data
// of its payload.
func (e privateEnv) deliveredData(t *testing.T, entity uuid.UUID) map[uuid.UUID]string {
	t.Helper()
	rows, err := e.pool.Query(context.Background(),
		`SELECT webhook_id, (payload -> 'data')::text FROM webhook_deliveries WHERE entity_id = $1`, entity)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var data string
		if err := rows.Scan(&id, &data); err != nil {
			t.Fatal(err)
		}
		out[id] = data
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e privateEnv) wantHooks(t *testing.T, what string, entity uuid.UUID, want ...webhook.Webhook) {
	t.Helper()
	got := e.deliveredData(t, entity)
	ids := make([]uuid.UUID, 0, len(got))
	for id := range got {
		ids = append(ids, id)
	}
	wantIDs := make([]uuid.UUID, len(want))
	for i, w := range want {
		wantIDs[i] = w.ID
	}
	names := map[uuid.UUID]string{e.a.ID: "A (workspace-wide)", e.b.ID: "B (private)", e.c.ID: "C (workspace project)"}
	label := func(s []uuid.UUID) []string {
		out := make([]string, len(s))
		for i, id := range s {
			out[i] = names[id]
		}
		slices.Sort(out)
		return out
	}
	if !slices.Equal(label(ids), label(wantIDs)) {
		t.Fatalf("%s: delivered to %v, want %v", what, label(ids), label(wantIDs))
	}
}

func TestWorkspaceHookSkipsPrivate(t *testing.T) {
	e := newPrivateEnv(t)

	inP := uuid.New()
	if err := e.emit(t, event.Change{Resource: event.Issue, Action: event.Create, EntityID: inP, ProjectIDs: []uuid.UUID{e.p.ID}}); err != nil {
		t.Fatal(err)
	}
	e.wantHooks(t, "issue in P", inP, e.b)

	inW := uuid.New()
	if err := e.emit(t, event.Change{Resource: event.Issue, Action: event.Create, EntityID: inW, ProjectIDs: []uuid.UUID{e.w.ID}}); err != nil {
		t.Fatal(err)
	}
	e.wantHooks(t, "issue in W", inW, e.a, e.c)

	label := uuid.New()
	if err := e.emit(t, event.Change{Resource: event.Label, Action: event.Create, EntityID: label}); err != nil {
		t.Fatal(err)
	}
	e.wantHooks(t, "label", label, e.a, e.b, e.c)
}

func TestMoveIntoPrivate(t *testing.T) {
	e := newPrivateEnv(t)
	moved := uuid.New()
	err := e.emit(t, event.Change{
		Resource: event.Issue, Action: event.Update, EntityID: moved, ProjectIDs: []uuid.UUID{e.w.ID, e.p.ID},
		Diff: map[string]audit.Change{"projectId": {From: e.w.ID, To: e.p.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The issue now lives in P: neither the workspace-wide webhook nor the one
	// of the project it left may see it there.
	e.wantHooks(t, "move W to P", moved, e.b)
}

func TestMoveOutOfPrivateHidesSource(t *testing.T) {
	e := newPrivateEnv(t)
	moved := uuid.New()
	err := e.emit(t, event.Change{
		Resource: event.Issue, Action: event.Update, EntityID: moved, ProjectIDs: []uuid.UUID{e.p.ID, e.w.ID},
		Diff: map[string]audit.Change{
			"projectId": {From: e.p.ID, To: e.w.ID}, "stateId": {From: uuid.New(), To: uuid.New()},
			"number": {From: 7, To: 1}, "parentId": {From: uuid.New(), To: nil},
			"milestoneId": {From: uuid.New(), To: nil}, "title": {From: "old", To: "new"},
			"completedAt": {From: time.Now(), To: nil}, "canceledAt": {From: nil, To: time.Now()},
			"assigneeId": {From: uuid.New(), To: nil},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.wantHooks(t, "move P to W", moved, e.a, e.b, e.c)
	got := e.deliveredData(t, moved)
	full := `["assigneeId", "canceledAt", "completedAt", "milestoneId", "number", "parentId", "projectId", "stateId", "title"]`
	hidden := `["title"]`
	if got[e.b.ID] != full {
		t.Errorf("B (scoped to P) built from diff %s, want %s", got[e.b.ID], full)
	}
	for name, h := range map[string]webhook.Webhook{"A (workspace-wide)": e.a, "C (workspace project)": e.c} {
		if got[h.ID] != hidden {
			t.Errorf("%s built from diff %s, want %s (nothing of P)", name, got[h.ID], hidden)
		}
	}
}

func TestMoveBetweenPrivateProjects(t *testing.T) {
	e := newPrivateEnv(t)
	q2, err := e.projects.Create(context.Background(), e.users.Admin, project.CreateInput{Key: "PRQ", Name: "Other", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	d := e.create(t, webhook.CreateInput{Enabled: true, Resources: []event.Resource{event.Issue}, ProjectID: &q2.ID})
	moved := uuid.New()
	err = e.emit(t, event.Change{
		Resource: event.Issue, Action: event.Update, EntityID: moved, ProjectIDs: []uuid.UUID{e.p.ID, q2.ID},
		Diff: map[string]audit.Change{"projectId": {From: e.p.ID, To: q2.ID}, "title": {From: "old", To: "new"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := e.deliveredData(t, moved)
	if len(got) != 1 || got[d.ID] != `["title"]` {
		t.Fatalf("deliveries = %v, want only the webhook of the target, built without the project left", got)
	}
}
