package project_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

// as returns a context that reads for u.
func as(u account.User) context.Context {
	return access.WithViewer(context.Background(), access.Of(u))
}

func listedIDs(ctx context.Context, t *testing.T, e env) []uuid.UUID {
	t.Helper()
	r, err := e.svc.List(ctx, false, page.Args{First: ptr(50)})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]uuid.UUID, len(r.Items))
	for i, p := range r.Items {
		ids[i] = p.ID
	}
	return ids
}

func byIDs(ctx context.Context, t *testing.T, e env, ids ...uuid.UUID) []uuid.UUID {
	t.Helper()
	ps, err := e.svc.ByIDs(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]uuid.UUID, len(ps))
	for i, p := range ps {
		out[i] = p.ID
	}
	return out
}

func TestPrivateProjectHiddenFromOutsider(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	outsider := testfx.AddUser(t, e.pool, e.users.Owner, account.RoleMember)
	w, err := e.svc.Create(ctx, e.users.Owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	// The Owner creates P; the Admin is not a member of it.
	p, err := e.svc.Create(ctx, e.users.Owner, project.CreateInput{Key: "OLD", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(ctx, e.users.Owner, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	p, err = e.svc.Update(ctx, e.users.Owner, p.ID, project.UpdateInput{Key: ptr("PRV")})
	if err != nil {
		t.Fatal(err)
	}

	for name, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		for _, ref := range []string{p.Key, p.ID.String(), "OLD", "prv"} {
			if _, err := e.svc.Get(ctx, ref); !errors.Is(err, kit.ErrNotFound) {
				t.Errorf("%s: Get(%s) = %v, want not found", name, ref, err)
			}
		}
		if got := listedIDs(ctx, t, e); !slices.Equal(got, []uuid.UUID{w.ID}) {
			t.Errorf("%s: List = %v, want only W", name, got)
		}
		if got := byIDs(ctx, t, e, p.ID, w.ID); !slices.Equal(got, []uuid.UUID{w.ID}) {
			t.Errorf("%s: ByIDs = %v, want only W", name, got)
		}
	}

	for name, u := range map[string]account.User{"member": e.users.Member, "admin": e.users.Admin} {
		ctx := as(u)
		for _, ref := range []string{p.Key, p.ID.String(), "OLD"} {
			got, err := e.svc.Get(ctx, ref)
			if err != nil || got.ID != p.ID {
				t.Errorf("%s: Get(%s) = %v, %v", name, ref, got.ID, err)
			}
		}
		if got := listedIDs(ctx, t, e); !slices.Contains(got, p.ID) || !slices.Contains(got, w.ID) {
			t.Errorf("%s: List = %v, want P and W", name, got)
		}
		if got := byIDs(ctx, t, e, p.ID, w.ID); !slices.Equal(got, []uuid.UUID{p.ID, w.ID}) {
			t.Errorf("%s: ByIDs = %v, want P and W", name, got)
		}
	}
}

func TestCreatePrivate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.svc.Create(ctx, e.users.Admin, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Visibility != access.Private {
		t.Fatalf("Visibility = %q, want private", p.Visibility)
	}
	got, err := e.svc.Get(as(e.users.Admin), p.ID.String())
	if err != nil || got.Visibility != access.Private {
		t.Fatalf("stored: %+v, %v", got, err)
	}
	if d := e.create(t, "WRK"); d.Visibility != access.Workspace {
		t.Fatalf("default Visibility = %q, want workspace", d.Visibility)
	}

	_, err = e.svc.Create(ctx, e.users.Member, project.CreateInput{Key: "MEM", Name: "Mine", Visibility: "private"})
	if !errors.Is(err, kit.ErrForbidden) {
		t.Fatalf("member Create = %v, want forbidden", err)
	}
	_, err = e.svc.Create(ctx, e.users.Admin, project.CreateInput{Key: "BAD", Name: "Bad", Visibility: "public"})
	wantInput(t, err, "visibility", kit.ReasonInvalidFormat)
	_, err = e.svc.Update(ctx, e.users.Admin, p.ID, project.UpdateInput{Visibility: ptr("")})
	wantInput(t, err, "visibility", kit.ReasonInvalidFormat)
}

func TestMakePrivateAddsActor(t *testing.T) {
	e, l := liveEnv(t)
	ctx := context.Background()
	w, err := e.svc.Create(ctx, e.users.Owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	l.Take(t)

	got, err := e.svc.Update(ctx, e.users.Admin, w.ID, project.UpdateInput{Visibility: ptr("private")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Visibility != access.Private {
		t.Fatalf("Visibility = %q, want private", got.Visibility)
	}
	members, err := e.svc.MemberIDs(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(members, []uuid.UUID{e.users.Owner.ID, e.users.Admin.ID}) {
		t.Fatalf("members = %v, want Owner and Admin", members)
	}
	h := e.history(t, w.ID)
	last := h[len(h)-1]
	if last.Action != "update" || changeFields(last) != "members,visibility" || last.ActorID == nil || *last.ActorID != e.users.Admin.ID {
		t.Fatalf("history entry = %+v", last)
	}
	for _, c := range last.Changes {
		if c.Field == "visibility" && (string(c.From) != `"workspace"` || string(c.To) != `"private"`) {
			t.Errorf("visibility change = %s → %s", c.From, c.To)
		}
	}
	from, to := memberChange(t, last)
	if !slices.Equal(from, []uuid.UUID{e.users.Owner.ID}) || !slices.Equal(to, members) {
		t.Errorf("members change = %v → %v, want [Owner] → %v", from, to, members)
	}
	wantAccessThen(t, l.Take(t), w.ID, e.users.Admin, "project update "+w.ID.String())

	// Only admins change visibility, members of the project included.
	if err := e.svc.AddMember(ctx, e.users.Admin, w.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	l.Take(t)
	_, err = e.svc.Update(ctx, e.users.Member, w.ID, project.UpdateInput{Visibility: ptr("workspace")})
	if !errors.Is(err, kit.ErrForbidden) {
		t.Fatalf("member Update(visibility) = %v, want forbidden", err)
	}
	members = append(members, e.users.Member.ID)

	// Back to workspace: members stay, the actor is not added again.
	if _, err := e.svc.Update(ctx, e.users.Admin, w.ID, project.UpdateInput{Visibility: ptr("workspace")}); err != nil {
		t.Fatal(err)
	}
	h = e.history(t, w.ID)
	if last := h[len(h)-1]; changeFields(last) != "visibility" {
		t.Fatalf("history entry = %+v", last)
	}
	if after, _ := e.svc.MemberIDs(ctx, w.ID); !slices.Equal(after, members) {
		t.Fatalf("members = %v, want %v", after, members)
	}
	wantAccessThen(t, l.Take(t), w.ID, e.users.Admin, "project update "+w.ID.String())

	// An actor who is a member already: only the visibility changes.
	if _, err := e.svc.Update(ctx, e.users.Owner, w.ID, project.UpdateInput{Visibility: ptr("private")}); err != nil {
		t.Fatal(err)
	}
	h = e.history(t, w.ID)
	if last := h[len(h)-1]; changeFields(last) != "visibility" || *last.ActorID != e.users.Owner.ID {
		t.Fatalf("history entry = %+v", last)
	}
	if after, _ := e.svc.MemberIDs(ctx, w.ID); !slices.Equal(after, members) {
		t.Fatalf("members = %v, want %v", after, members)
	}
	wantAccessThen(t, l.Take(t), w.ID, e.users.Owner, "project update "+w.ID.String())
}

// wantAccessThen checks that got is an access event, which tells the live hub
// that who sees a project changed, followed by want.
func wantAccessThen(t *testing.T, got []live.Event, p uuid.UUID, actor account.User, want ...string) {
	t.Helper()
	if len(got) == 0 || got[0].Kind != live.KindAccess || len(got[0].ProjectIDs) != 0 {
		t.Fatalf("events = %q, want an access event first", describe(got))
	}
	wantEvents(t, got[1:], p, actor, want...)
}

func TestWriteIntoHiddenProjectNotFound(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	outsider := testfx.AddUser(t, e.pool, e.users.Owner, account.RoleMember)
	p, err := e.svc.Create(ctx, e.users.Owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(ctx, e.users.Owner, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	lock := func(v access.Viewer) error {
		return kit.InTx(ctx, e.pool, q.New(e.pool), func(tx *q.Queries) error {
			_, err := e.svc.LockWritable(ctx, tx, v, p.ID)
			return err
		})
	}
	if err := lock(access.Of(outsider)); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("outsider LockWritable = %v, want not found", err)
	}
	if err := lock(access.Viewer{}); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("no viewer LockWritable = %v, want not found", err)
	}
	for _, v := range []access.Viewer{access.Of(e.users.Member), access.Of(e.users.Admin), access.System} {
		if err := lock(v); err != nil {
			t.Fatalf("LockWritable(%+v) = %v", v, err)
		}
	}

	// Hidden comes before read-only: an archived hidden project is not found.
	if _, err := e.svc.SetArchived(ctx, e.users.Admin, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := lock(access.Of(outsider)); !errors.Is(err, kit.ErrNotFound) {
		t.Fatalf("outsider LockWritable(archived) = %v, want not found", err)
	}
	wantInput(t, lock(access.Of(e.users.Member)), "projectId", kit.ReasonArchived)
}

func TestStatesOfPrivateHidden(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	outsider := testfx.AddUser(t, e.pool, e.users.Owner, account.RoleMember)
	w, err := e.svc.Create(ctx, e.users.Owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Create(ctx, e.users.Owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(ctx, e.users.Owner, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	stateIDs := func(id uuid.UUID) []uuid.UUID {
		sts, err := e.svc.States(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]uuid.UUID, len(sts))
		for i, s := range sts {
			out[i] = s.ID
		}
		return out
	}
	wStates, pStates := stateIDs(w.ID), stateIDs(p.ID)
	ids := append(slices.Clone(wStates), pStates...)
	projects := []uuid.UUID{w.ID, p.ID}

	for name, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		sts, err := e.svc.StatesByIDs(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		if len(sts) != len(wStates) {
			t.Errorf("%s: StatesByIDs = %d states, want the %d of the workspace project", name, len(sts), len(wStates))
		}
		for _, s := range sts {
			if s.ProjectID != w.ID {
				t.Errorf("%s: StatesByIDs has a state of P", name)
			}
		}
		if sts, err := e.svc.StatesByIDs(ctx, pStates); err != nil || len(sts) != 0 {
			t.Errorf("%s: StatesByIDs(P states) = %v, %v; want none", name, sts, err)
		}
		by, err := e.svc.StatesByProjects(ctx, projects)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := by[p.ID]; ok || len(by[w.ID]) != len(wStates) {
			t.Errorf("%s: StatesByProjects = %v, want nothing of P", name, by)
		}
	}
	for name, u := range map[string]account.User{"member": e.users.Member, "admin": e.users.Admin} {
		ctx := as(u)
		if sts, err := e.svc.StatesByIDs(ctx, ids); err != nil || len(sts) != len(ids) {
			t.Errorf("%s: StatesByIDs = %d, %v; want %d", name, len(sts), err, len(ids))
		}
		if by, err := e.svc.StatesByProjects(ctx, projects); err != nil || len(by[p.ID]) != len(pStates) {
			t.Errorf("%s: StatesByProjects = %v, %v", name, by, err)
		}
	}
}
