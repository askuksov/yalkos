package linearpayload_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/webhook/linearpayload"
)

// A move out of a private project reaches workspace-wide webhooks without a
// trace of the project it left; a webhook of that project still gets it whole.
func TestMoveOutOfPrivateHidesSource(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.projects.Create(ctx, e.users.Admin, project.CreateInput{Key: "PRV", Name: "Secret plans", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	e.issue(t, issue.CreateInput{ProjectID: &p.ID, Title: "one"})
	parent := e.issue(t, issue.CreateInput{ProjectID: &p.ID, Title: "parent"})
	ms, err := e.milestones.Create(ctx, e.users.Admin, p.ID, milestone.CreateInput{Name: "Secret milestone"})
	if err != nil {
		t.Fatal(err)
	}
	i := e.issue(t, issue.CreateInput{ParentID: &parent.ID, MilestoneID: &ms.ID, Title: "moved"})
	state := e.state(t, p.ID, "Todo")

	client, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	hooks := webhook.New(e.pool, webhook.Options{
		Now: func() time.Time { return e.now }, AllowPrivate: true, BaseURL: base,
		Builder: linearpayload.New(base), Queue: client,
	})
	issues := []event.Resource{event.Issue}
	create := func(scope *uuid.UUID) webhook.Webhook {
		w, err := hooks.Create(ctx, e.users.Admin, webhook.CreateInput{
			URL: "https://hooks.example.com/yalkos", Resources: issues, Enabled: true, ProjectID: scope,
		})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	all, scoped := create(nil), create(&p.ID)
	e.issues.SetEmitter(hooks)

	if _, err := e.issues.Move(ctx, e.users.Admin, i.ID, e.ylk.ID, nil); err != nil {
		t.Fatal(err)
	}

	payload := func(w webhook.Webhook) string {
		t.Helper()
		var s string
		err := e.pool.QueryRow(ctx,
			`SELECT payload::text FROM webhook_deliveries WHERE webhook_id = $1 AND entity_id = $2`, w.ID, i.ID).Scan(&s)
		if err != nil {
			t.Fatalf("delivery of %s: %v", w.ID, err)
		}
		return s
	}
	got := payload(all)
	for name, secret := range map[string]string{
		"project id": p.ID.String(), "project key": "PRV", "project name": "Secret plans",
		"state id": state.ID.String(), "parent id": parent.ID.String(),
		"milestone id": ms.ID.String(), "milestone name": "Secret milestone",
	} {
		if strings.Contains(got, secret) {
			t.Errorf("workspace-wide payload has the private %s %q", name, secret)
		}
	}
	if t.Failed() {
		t.Logf("payload: %s", got)
	}
	uf := obj(t, []byte(got))["updatedFrom"].(map[string]any)
	for _, k := range []string{"teamId", "identifier", "number", "stateId", "parentId", "projectId"} {
		if v, ok := uf[k]; ok {
			t.Errorf("workspace-wide updatedFrom.%s = %v, want absent", k, v)
		}
	}
	if d := obj(t, []byte(got))["data"].(map[string]any); d["teamId"] != e.ylk.ID.String() {
		t.Errorf("workspace-wide data.teamId = %v, want %s", d["teamId"], e.ylk.ID)
	}

	whole := obj(t, []byte(payload(scoped)))["updatedFrom"].(map[string]any)
	if whole["teamId"] != p.ID.String() || whole["identifier"] != "PRV-3" || whole["stateId"] != state.ID.String() {
		t.Errorf("updatedFrom for the webhook of the private project = %v, want its team, identifier and state", whole)
	}
}
