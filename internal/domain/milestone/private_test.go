package milestone_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/testfx"
)

// as returns a context that reads for u.
func as(u account.User) context.Context {
	return access.WithViewer(context.Background(), access.Of(u))
}

func milestoneIDs(ms []milestone.Milestone) map[uuid.UUID]bool {
	out := make(map[uuid.UUID]bool, len(ms))
	for _, m := range ms {
		out[m.ID] = true
	}
	return out
}

func TestMilestonesOfPrivateHidden(t *testing.T) {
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
	open := e.create(t, "open")
	secret, err := e.milestones.Create(ctx, e.users.Member, p.ID, milestone.CreateInput{Name: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	ids := []uuid.UUID{open.ID, secret.ID}
	projects := []uuid.UUID{e.ylk.ID, p.ID}

	for name, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		_, err := e.milestones.Get(ctx, secret.ID)
		var nf kit.NotFoundError
		if !errors.Is(err, kit.ErrNotFound) || !errors.As(err, &nf) || nf.Entity != "Milestone" {
			t.Errorf("%s: Get = %v, want Milestone not found", name, err)
		}
		if _, err := e.milestones.Get(ctx, open.ID); err != nil {
			t.Errorf("%s: Get(workspace milestone) = %v", name, err)
		}
		all, err := e.milestones.ListAll(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := milestoneIDs(all); got[secret.ID] || !got[open.ID] {
			t.Errorf("%s: ListAll = %v, want the workspace milestone only", name, got)
		}
		by, err := e.milestones.ByIDs(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		if len(by) != 1 || by[0].ID != open.ID {
			t.Errorf("%s: ByIDs = %v, want the workspace milestone only", name, by)
		}
		for _, done := range []bool{true, false} {
			grouped, err := e.milestones.ByProjects(ctx, projects, done)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := grouped[p.ID]; ok || len(grouped[e.ylk.ID]) != 1 {
				t.Errorf("%s: ByProjects(includeDone %v) = %v, want nothing of P", name, done, grouped)
			}
			list, err := e.milestones.List(ctx, p.ID, done)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 0 {
				t.Errorf("%s: List(P, includeDone %v) = %v, want none", name, done, list)
			}
		}
		prog, err := e.milestones.Progress(ctx, []uuid.UUID{secret.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(prog) != 0 {
			t.Errorf("%s: Progress(P milestone) = %v, want empty", name, prog)
		}
	}

	// A member of P and an Admin who is not one see everything.
	for name, u := range map[string]account.User{"member": e.users.Member, "admin": e.users.Admin} {
		ctx := as(u)
		if _, err := e.milestones.Get(ctx, secret.ID); err != nil {
			t.Errorf("%s: Get = %v", name, err)
		}
		all, err := e.milestones.ListAll(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := milestoneIDs(all); !got[secret.ID] || !got[open.ID] {
			t.Errorf("%s: ListAll = %v, want both", name, got)
		}
		if by, err := e.milestones.ByIDs(ctx, ids); err != nil || len(by) != 2 {
			t.Errorf("%s: ByIDs = %v, %v; want both", name, by, err)
		}
		grouped, err := e.milestones.ByProjects(ctx, projects, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(grouped[p.ID]) != 1 || grouped[p.ID][0].ID != secret.ID {
			t.Errorf("%s: ByProjects = %v", name, grouped)
		}
		if list, err := e.milestones.List(ctx, p.ID, false); err != nil || len(list) != 1 {
			t.Errorf("%s: List(P) = %v, %v; want the milestone", name, list, err)
		}
		prog, err := e.milestones.Progress(ctx, []uuid.UUID{secret.ID})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := prog[secret.ID]; !ok || len(prog) != 1 {
			t.Errorf("%s: Progress = %v, want the milestone", name, prog)
		}
	}
}

// privateWithMember creates a private project with the Member in it and an
// outsider (a Member of the workspace who is not in the project).
func privateWithMember(t *testing.T, e env) (project.Project, account.User) {
	t.Helper()
	ctx := context.Background()
	p, err := e.projects.Create(ctx, e.users.Owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.projects.AddMember(ctx, e.users.Owner, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	return p, testfx.AddUser(t, e.pool, e.users.Owner, account.RoleMember)
}

func wantNotMember(t *testing.T, what string, err error) {
	t.Helper()
	var in *kit.InputError
	if !errors.As(err, &in) || in.Field != "leadId" || in.Reason != kit.ReasonNotMember {
		t.Errorf("%s = %v, want leadId not_member", what, err)
	}
}

func TestLeadMustSeePrivateProject(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, outsider := privateWithMember(t, e)

	_, err := e.milestones.Create(ctx, e.users.Member, p.ID, milestone.CreateInput{Name: "m", LeadID: &outsider.ID})
	wantNotMember(t, "Create with outsider lead", err)

	m, err := e.milestones.Create(ctx, e.users.Member, p.ID, milestone.CreateInput{Name: "member led", LeadID: &e.users.Member.ID})
	if err != nil {
		t.Fatalf("Create with member lead: %v", err)
	}
	_, err = e.milestones.Update(ctx, e.users.Member, m.ID, milestone.Patch{LeadID: kit.Opt[uuid.UUID]{Set: true, Value: &outsider.ID}})
	wantNotMember(t, "Update to outsider lead", err)

	// An Admin who is not a member sees every project.
	if _, err := e.milestones.Create(ctx, e.users.Member, p.ID, milestone.CreateInput{Name: "admin led", LeadID: &e.users.Admin.ID}); err != nil {
		t.Errorf("Create with admin lead: %v", err)
	}
	if _, err := e.milestones.Create(ctx, e.users.Member, e.ylk.ID, milestone.CreateInput{Name: "open", LeadID: &outsider.ID}); err != nil {
		t.Errorf("Create in workspace project with outsider lead: %v", err)
	}
}

// A lead stored before the rule stays until the lead itself is changed.
func TestUpdateKeepsUntouchedHiddenLead(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, outsider := privateWithMember(t, e)
	m, err := e.milestones.Create(ctx, e.users.Member, p.ID, milestone.CreateInput{Name: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE milestones SET lead_id = $1 WHERE id = $2`, outsider.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	name := "renamed"
	got, err := e.milestones.Update(ctx, e.users.Member, m.ID, milestone.Patch{Name: &name})
	if err != nil {
		t.Fatalf("Update name: %v", err)
	}
	if got.LeadID == nil || *got.LeadID != outsider.ID {
		t.Errorf("lead = %v, want unchanged %v", got.LeadID, outsider.ID)
	}
}

func TestClearLeadInPrivateProject(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, _ := privateWithMember(t, e)
	m, err := e.milestones.Create(ctx, e.users.Member, p.ID, milestone.CreateInput{Name: "m", LeadID: &e.users.Member.ID})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.milestones.Update(ctx, e.users.Member, m.ID, milestone.Patch{LeadID: kit.Opt[uuid.UUID]{Set: true}})
	if err != nil {
		t.Fatalf("Update lead to none: %v", err)
	}
	if got.LeadID != nil {
		t.Errorf("lead = %v, want none", *got.LeadID)
	}
}
