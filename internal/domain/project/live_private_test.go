package project_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/live"
)

// kinds writes events as "kind action" in order.
func kinds(es []live.Event) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = string(e.Kind) + " " + e.Action
	}
	return out
}

func wantKinds(t *testing.T, got []live.Event, want ...string) {
	t.Helper()
	if k := kinds(got); !slices.Equal(k, want) {
		t.Fatalf("events = %q, want %q", k, want)
	}
}

// TestPrivateAccessPublish checks that every change of who sees a private
// project sends an access event, placed so that the hub judges the events
// around it by the right member list: before those of the change, after the
// removals of a deleted project.
func TestPrivateAccessPublish(t *testing.T) {
	e, l := liveEnv(t)
	pub := live.NewPublisher(time.Now)
	e.svc.SetEmitter(pub)
	ctx := context.Background()

	p, err := e.svc.Create(ctx, e.users.Admin, project.CreateInput{Key: "SEC", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "access ", "project create")

	if err := e.svc.AddMember(ctx, e.users.Admin, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "access ", "project update")
	// Adding again changes nothing and sends nothing.
	if err := e.svc.AddMember(ctx, e.users.Admin, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t))

	// The member leaves: the access event comes before their unassignment.
	assignedIssue(t, e, p.ID, 1, &e.users.Member.ID)
	if err := e.svc.RemoveMember(ctx, e.users.Admin, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "access ", "issue update", "project update")

	// A change that keeps who sees the project sends no access event.
	if _, err := e.svc.Update(ctx, e.users.Admin, p.ID, project.UpdateInput{Name: ptr("Hidden")}); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "project update")

	if _, err := e.svc.Update(ctx, e.users.Admin, p.ID, project.UpdateInput{Visibility: ptr("workspace")}); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "access ", "project update")

	assignedIssue(t, e, p.ID, 2, &e.users.Member.ID)
	if _, err := e.svc.Update(ctx, e.users.Admin, p.ID, project.UpdateInput{Visibility: ptr("private")}); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "access ", "issue update", "project update")

	if err := e.svc.Delete(ctx, e.users.Owner, p.ID, "SEC"); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "issue remove", "issue remove", "project remove", "access ")
}

// A workspace project's members and delete do not change who sees it.
func TestWorkspaceMembersSendNoAccess(t *testing.T) {
	e, l := liveEnv(t)
	ctx := context.Background()
	p := e.create(t, "YLK")
	l.Take(t)
	if err := e.svc.AddMember(ctx, e.users.Admin, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemoveMember(ctx, e.users.Admin, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, e.users.Owner, p.ID, "YLK"); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, l.Take(t), "project update", "project update", "project remove")
}
