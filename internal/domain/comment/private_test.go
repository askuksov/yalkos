package comment_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/domain/timeline"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

// as returns a context that reads for u.
func as(u account.User) context.Context {
	return access.WithViewer(context.Background(), access.Of(u))
}

func TestCommentByIDHidden(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	outsider := testfx.AddUser(t, e.pool, e.users.Owner, account.RoleMember)
	p, err := e.projects.Create(ctx, e.users.Owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.projects.AddMember(ctx, e.users.Owner, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	pIssue, err := e.issues.Create(ctx, e.users.Member, issue.CreateInput{ProjectID: &p.ID, Title: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	open := e.post(t, "open")
	secret, err := e.comments.Create(ctx, e.users.Member, pIssue.ID, "secret words", nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := []uuid.UUID{open.ID, secret.ID}
	tl := func(ctx context.Context) int {
		r, err := timeline.List(ctx, q.New(e.pool), pIssue.ID, page.Args{First: ptr(50)})
		if err != nil {
			t.Fatal(err)
		}
		return len(r.Items)
	}

	for name, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		cs, err := e.comments.ByIDs(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) != 1 || cs[0].ID != open.ID {
			t.Errorf("%s: ByIDs = %v, want the workspace comment only", name, cs)
		}
		r, err := e.comments.List(ctx, pIssue.ID, page.Args{First: ptr(10)})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Items) != 0 {
			t.Errorf("%s: List(P issue) = %v, want none", name, r.Items)
		}
		counts, err := e.comments.Counts(ctx, []uuid.UUID{pIssue.ID, e.issue.ID})
		if err != nil {
			t.Fatal(err)
		}
		if counts[pIssue.ID] != 0 || counts[e.issue.ID] != 1 {
			t.Errorf("%s: Counts = %v, want 0 for the P issue", name, counts)
		}
		if n := tl(ctx); n != 0 {
			t.Errorf("%s: timeline of the P issue has %d items, want none", name, n)
		}
	}

	for name, u := range map[string]account.User{"member": e.users.Member, "admin": e.users.Admin} {
		ctx := as(u)
		if cs, err := e.comments.ByIDs(ctx, ids); err != nil || len(cs) != 2 {
			t.Errorf("%s: ByIDs = %v, %v; want both", name, cs, err)
		}
		if r, err := e.comments.List(ctx, pIssue.ID, page.Args{First: ptr(10)}); err != nil || len(r.Items) != 1 {
			t.Errorf("%s: List(P issue) = %v, %v", name, r.Items, err)
		}
		if counts, err := e.comments.Counts(ctx, []uuid.UUID{pIssue.ID}); err != nil || counts[pIssue.ID] != 1 {
			t.Errorf("%s: Counts = %v, %v", name, counts, err)
		}
		if n := tl(ctx); n == 0 {
			t.Errorf("%s: timeline of the P issue is empty", name)
		}
	}
}
