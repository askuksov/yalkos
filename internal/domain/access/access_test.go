package access_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

type world struct {
	pool            *pgxpool.Pool
	users           testfx.Users
	outsider        account.User
	workspace, priv uuid.UUID
	empty           uuid.UUID
}

// newWorld builds a workspace project W, a private project P whose only
// members are its creator (Owner) and Member, and a private project E with no
// members at all; outsider is a member of none.
func newWorld(t *testing.T) world {
	t.Helper()
	ctx := context.Background()
	pool, users, now := testfx.New(t)
	outsider := testfx.AddUser(t, pool, users.Owner, account.RoleMember)
	svc := project.New(pool, now)
	w, err := svc.Create(ctx, users.Owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Create(ctx, users.Owner, project.CreateInput{Key: "PRV", Name: "Private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMember(ctx, users.Owner, p.ID, users.Member.ID); err != nil {
		t.Fatal(err)
	}
	e, err := svc.Create(ctx, users.Owner, project.CreateInput{Key: "EMP", Name: "Empty"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM project_members WHERE project_id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE projects SET visibility = 'private' WHERE id = ANY($1)`, []uuid.UUID{p.ID, e.ID}); err != nil {
		t.Fatal(err)
	}
	return world{pool: pool, users: users, outsider: outsider, workspace: w.ID, priv: p.ID, empty: e.ID}
}

func TestRuleAgreesWithSQL(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	db := q.New(w.pool)
	snap, err := access.LoadSnapshot(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		viewer  access.Viewer
		w, p, e bool
		perUser bool // the snapshot answers for users, not for System
	}{
		{"owner", access.Of(w.users.Owner), true, true, true, true},
		{"admin", access.Of(w.users.Admin), true, true, true, true},
		{"system", access.System, true, true, true, false},
		{"member of P", access.Of(w.users.Member), true, true, false, true},
		{"outsider", access.Of(w.outsider), true, false, false, true},
		{"no viewer", access.Viewer{}, true, false, false, true},
	}
	for _, c := range cases {
		for _, pr := range []struct {
			label string
			id    uuid.UUID
			want  bool
		}{{"W", w.workspace, c.w}, {"P", w.priv, c.p}, {"E", w.empty, c.e}} {
			err := access.Check(ctx, db, c.viewer, pr.id)
			if err != nil && !errors.Is(err, kit.ErrNotFound) {
				t.Fatalf("%s/%s: Check: %v", c.name, pr.label, err)
			}
			if err != nil {
				var nf kit.NotFoundError
				if !errors.As(err, &nf) || nf.Entity != "Project" {
					t.Errorf("%s/%s: Check error = %v, want Project not found", c.name, pr.label, err)
				}
			}
			if got := err == nil; got != pr.want {
				t.Errorf("%s/%s: SQL sees = %v, want %v", c.name, pr.label, got, pr.want)
			}
			if c.perUser {
				if got := snap.CanSee(c.viewer.User, pr.id); got != pr.want {
					t.Errorf("%s/%s: Go sees = %v, want %v", c.name, pr.label, got, pr.want)
				}
			}
		}

		// VisibleSet goes through the set form, visible_project_ids.
		missing := uuid.New()
		set, err := access.VisibleSet(ctx, db, c.viewer, []uuid.UUID{w.workspace, w.priv, w.empty, missing})
		if err != nil {
			t.Fatal(err)
		}
		if set[w.workspace] != c.w || set[w.priv] != c.p || set[w.empty] != c.e || set[missing] {
			t.Errorf("%s: VisibleSet = %v, want W=%v P=%v E=%v", c.name, set, c.w, c.p, c.e)
		}
		if err := access.Check(ctx, db, c.viewer, missing); !errors.Is(err, kit.ErrNotFound) {
			t.Errorf("%s: Check(missing) = %v, want not found", c.name, err)
		}
	}

	// A project the snapshot has never heard of is seen by admins only, as a
	// missing project is.
	unknown := uuid.New()
	if snap.Has(unknown) || snap.CanSee(w.outsider.ID, unknown) || snap.CanSee(w.users.Member.ID, unknown) {
		t.Error("snapshot shows an unknown project to a member")
	}
	if !snap.CanSee(w.users.Admin.ID, unknown) {
		t.Error("snapshot hides an unknown project from an admin")
	}
	if !snap.Has(w.workspace) || !snap.Has(w.priv) || !snap.Has(w.empty) {
		t.Error("snapshot does not know every project")
	}
}

func TestUsersWhoCanSee(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	db := q.New(w.pool)
	u := w.users
	got, err := access.UsersWhoCanSee(ctx, db, w.priv, []uuid.UUID{u.Owner.ID, u.Admin.ID, u.Member.ID, w.outsider.ID})
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]bool{u.Owner.ID: true, u.Admin.ID: true, u.Member.ID: true, w.outsider.ID: false}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for id, v := range want {
		if got[id] != v {
			t.Errorf("user %s: got %v, want %v", id, got[id], v)
		}
	}

	all, err := access.UsersWhoCanSee(ctx, db, w.workspace, []uuid.UUID{w.outsider.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !all[w.outsider.ID] {
		t.Error("outsider cannot see the workspace project")
	}

	everyone := []uuid.UUID{u.Owner.ID, u.Admin.ID, u.Member.ID, w.outsider.ID}
	none, err := access.UsersWhoCanSee(ctx, db, uuid.New(), everyone)
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != len(everyone) {
		t.Fatalf("missing project: got %v, want an answer for each user", none)
	}
	for id, v := range none {
		if v {
			t.Errorf("missing project: user %s can see it", id)
		}
	}
}

func TestViewerContext(t *testing.T) {
	if v := access.From(context.Background()); v != (access.Viewer{}) {
		t.Errorf("From(empty) = %+v, want zero", v)
	}
	v := access.Viewer{User: uuid.New()}
	if got := access.From(access.WithViewer(context.Background(), v)); got != v {
		t.Errorf("From = %+v, want %+v", got, v)
	}
	for in, want := range map[string]bool{"workspace": true, "private": true, "public": false, "": false} {
		if access.Valid(in) != want {
			t.Errorf("Valid(%q) = %v", in, !want)
		}
	}
}
