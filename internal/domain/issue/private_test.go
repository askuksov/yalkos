package issue_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event/eventtest"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/testfx"
)

// privateWorld is newEnv plus a private project P (key PRV, created as OLD)
// whose members are the Owner and Member, and an outsider who is a member of
// nothing. The Admin is not a member of P. wIssue is in the workspace project
// YLK, pIssue (PRV-1, formerly OLD-1) in P; both were created by Member.
type privateWorld struct {
	env
	outsider       account.User
	p              project.Project
	wIssue, pIssue issue.Issue
}

func newPrivateWorld(t *testing.T) privateWorld {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	w := privateWorld{env: e, outsider: testfx.AddUser(t, e.pool, e.users.Owner, account.RoleMember)}
	p, err := e.projects.Create(ctx, e.users.Owner, project.CreateInput{Key: "OLD", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.projects.AddMember(ctx, e.users.Owner, p.ID, e.users.Member.ID); err != nil {
		t.Fatal(err)
	}
	w.wIssue = e.create(t, "open work")
	w.pIssue = e.createIn(t, p.ID, "secret thing")
	if w.p, err = e.projects.Update(ctx, e.users.Owner, p.ID, project.UpdateInput{Key: ptr("PRV")}); err != nil {
		t.Fatal(err)
	}
	return w
}

// as returns a context that reads for u.
func as(u account.User) context.Context {
	return access.WithViewer(context.Background(), access.Of(u))
}

func listIDs(ctx context.Context, t *testing.T, s *issue.Service, f issue.Filter) []uuid.UUID {
	t.Helper()
	r, err := s.List(ctx, f, issue.Order{Field: issue.CreatedAt}, page.Args{First: ptr(50)})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]uuid.UUID, len(r.Items))
	for i, it := range r.Items {
		ids[i] = it.ID
	}
	return ids
}

func countOf(ctx context.Context, t *testing.T, s *issue.Service, f issue.Filter) int {
	t.Helper()
	n, err := s.Count(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestListAndSearchSkipHidden(t *testing.T) {
	w := newPrivateWorld(t)
	child := w.createInParent(t, w.pIssue.ID)
	all := []uuid.UUID{w.wIssue.ID, w.pIssue.ID, child.ID}
	inP := issue.Filter{Project: &issue.IDCond{Eq: &w.p.ID}}
	search := func(s string) issue.Filter { return issue.Filter{Search: &s} }

	for name, ctx := range map[string]context.Context{"outsider": as(w.outsider), "no viewer": context.Background()} {
		if got := listIDs(ctx, t, w.issues, issue.Filter{}); !slices.Equal(got, []uuid.UUID{w.wIssue.ID}) {
			t.Errorf("%s: List = %v, want only the workspace issue", name, got)
		}
		for label, f := range map[string]issue.Filter{
			"Project.Eq": inP, "Search secret": search("secret"), "Search PRV-1": search("PRV-1"),
			"Search OLD-1": search("OLD-1"), "Any": {Any: []issue.Filter{inP}}, "IncludeArchived": {IncludeArchived: true},
		} {
			got := listIDs(ctx, t, w.issues, f)
			if slices.Contains(got, w.pIssue.ID) || slices.Contains(got, child.ID) {
				t.Errorf("%s: List %s = %v, has issues of P", name, label, got)
			}
			if n := countOf(ctx, t, w.issues, f); n != len(got) {
				t.Errorf("%s: Count %s = %d, want %d", name, label, n, len(got))
			}
		}
		if n := countOf(ctx, t, w.issues, issue.Filter{}); n != 1 {
			t.Errorf("%s: Count = %d, want 1", name, n)
		}
		kids, err := w.issues.ChildrenOf(ctx, []uuid.UUID{w.pIssue.ID}, issue.Order{}, page.Args{First: ptr(10)})
		if err != nil {
			t.Fatal(err)
		}
		if got := kids[w.pIssue.ID].Items; len(got) != 0 {
			t.Errorf("%s: ChildrenOf(P issue) = %v, want none", name, got)
		}
	}

	// Members of P, the Owner and an Admin who is not a member see everything.
	for name, u := range map[string]account.User{"member": w.users.Member, "owner": w.users.Owner, "admin": w.users.Admin} {
		ctx := as(u)
		if got := listIDs(ctx, t, w.issues, issue.Filter{}); !slices.Equal(got, all) {
			t.Errorf("%s: List = %v, want %v", name, got, all)
		}
		if got := listIDs(ctx, t, w.issues, search("secret")); !slices.Equal(got, []uuid.UUID{w.pIssue.ID}) {
			t.Errorf("%s: Search secret = %v", name, got)
		}
		if got := listIDs(ctx, t, w.issues, search("OLD-1")); !slices.Equal(got, []uuid.UUID{w.pIssue.ID}) {
			t.Errorf("%s: Search OLD-1 = %v", name, got)
		}
		if n := countOf(ctx, t, w.issues, issue.Filter{}); n != 3 {
			t.Errorf("%s: Count = %d, want 3", name, n)
		}
		kids, err := w.issues.ChildrenOf(ctx, []uuid.UUID{w.pIssue.ID}, issue.Order{}, page.Args{First: ptr(10)})
		if err != nil {
			t.Fatal(err)
		}
		if got := kids[w.pIssue.ID].Items; len(got) != 1 || got[0].ID != child.ID {
			t.Errorf("%s: ChildrenOf(P issue) = %v", name, got)
		}
	}
}

func (w privateWorld) createInParent(t *testing.T, parent uuid.UUID) issue.Issue {
	t.Helper()
	i, err := w.issues.Create(context.Background(), w.users.Member, issue.CreateInput{ParentID: &parent, Title: "child"})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestGetHidesPrivateByIdentifier(t *testing.T) {
	w := newPrivateWorld(t)
	refs := []string{"PRV-1", "prv-1", w.pIssue.ID.String(), "OLD-1"}
	for name, ctx := range map[string]context.Context{"outsider": as(w.outsider), "no viewer": context.Background()} {
		for _, ref := range refs {
			if _, err := w.issues.Get(ctx, ref); !errors.Is(err, kit.ErrNotFound) {
				t.Errorf("%s: Get(%s) = %v, want not found", name, ref, err)
			}
		}
		got, err := w.issues.ByIDs(ctx, []uuid.UUID{w.pIssue.ID, w.wIssue.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ID != w.wIssue.ID {
			t.Errorf("%s: ByIDs = %v, want only the workspace issue", name, got)
		}
	}
	for _, u := range []account.User{w.users.Member, w.users.Admin} {
		for _, ref := range refs {
			got, err := w.issues.Get(as(u), ref)
			if err != nil || got.ID != w.pIssue.ID || got.Identifier != "PRV-1" {
				t.Errorf("%s: Get(%s) = %+v, %v", u.Email, ref, got, err)
			}
		}
		if got, err := w.issues.ByIDs(as(u), []uuid.UUID{w.pIssue.ID}); err != nil || len(got) != 1 {
			t.Errorf("%s: ByIDs = %v, %v", u.Email, got, err)
		}
	}
}

func TestCountsSkipHiddenIssues(t *testing.T) {
	w := newPrivateWorld(t)
	child := w.createInParent(t, w.pIssue.ID)
	ids := []uuid.UUID{w.p.ID, w.ylk.ID}

	for name, ctx := range map[string]context.Context{"outsider": as(w.outsider), "no viewer": context.Background()} {
		byCreator, err := w.issues.CountByCreators(ctx, []uuid.UUID{w.users.Member.ID})
		if err != nil {
			t.Fatal(err)
		}
		if n := byCreator[w.users.Member.ID]; n != 1 {
			t.Errorf("%s: CountByCreators = %d, want 1 (workspace only)", name, n)
		}
		byProject, err := w.issues.CountByProjects(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		if n, ok := byProject[w.p.ID]; ok || byProject[w.ylk.ID] != 1 {
			t.Errorf("%s: CountByProjects = %v (P: %d), want only YLK = 1", name, byProject, n)
		}
		prog, err := w.issues.SubIssueProgress(ctx, []uuid.UUID{w.pIssue.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(prog) != 0 {
			t.Errorf("%s: SubIssueProgress = %v, want empty", name, prog)
		}
	}

	ctx := as(w.users.Member)
	byCreator, err := w.issues.CountByCreators(ctx, []uuid.UUID{w.users.Member.ID})
	if err != nil {
		t.Fatal(err)
	}
	if n := byCreator[w.users.Member.ID]; n != 3 {
		t.Errorf("member: CountByCreators = %d, want 3", n)
	}
	byProject, err := w.issues.CountByProjects(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	if byProject[w.p.ID] != 2 || byProject[w.ylk.ID] != 1 {
		t.Errorf("member: CountByProjects = %v", byProject)
	}
	prog, err := w.issues.SubIssueProgress(ctx, []uuid.UUID{w.pIssue.ID})
	if err != nil {
		t.Fatal(err)
	}
	if prog[w.pIssue.ID].Total != 1 {
		t.Errorf("member: SubIssueProgress = %v (child %s)", prog, child.ID)
	}
}

// wantSameError requires got to be the error the same call gives for a
// missing object: hidden reads as nonexistent.
func wantSameError(t *testing.T, label string, got, missing error) {
	t.Helper()
	if got == nil || missing == nil {
		t.Fatalf("%s: err = %v, missing = %v; want errors", label, got, missing)
	}
	var gi, mi *kit.InputError
	switch {
	case errors.As(missing, &mi):
		if !errors.As(got, &gi) || gi.Field != mi.Field || gi.Reason != mi.Reason {
			t.Errorf("%s: err = %v, want %v as for a missing one", label, got, missing)
		}
	case errors.Is(missing, kit.ErrNotFound):
		var gn, mn kit.NotFoundError
		if !errors.As(got, &gn) || !errors.As(missing, &mn) || gn.Entity != mn.Entity {
			t.Errorf("%s: err = %v, want %v as for a missing one", label, got, missing)
		}
	default:
		t.Fatalf("%s: missing gives %v", label, missing)
	}
}

func TestWriteIntoHiddenIssueNotFound(t *testing.T) {
	w := newPrivateWorld(t)
	ctx := context.Background()
	o := w.outsider
	missing := uuid.New()
	title := "x"

	_, err := w.issues.Update(ctx, o, w.pIssue.ID, issue.Patch{Title: &title})
	if !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("Update = %v, want not found", err)
	}
	if err := w.issues.Delete(ctx, o, w.pIssue.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("Delete = %v, want not found", err)
	}

	_, got := w.issues.Create(ctx, o, issue.CreateInput{ProjectID: &w.p.ID, Title: title})
	_, miss := w.issues.Create(ctx, o, issue.CreateInput{ProjectID: &missing, Title: title})
	wantSameError(t, "Create in P", got, miss)

	// A hidden parent reads as a missing one, with or without a project.
	_, got = w.issues.Create(ctx, o, issue.CreateInput{ParentID: &w.pIssue.ID, Title: title})
	_, miss = w.issues.Create(ctx, o, issue.CreateInput{ParentID: &missing, Title: title})
	wantSameError(t, "Create under a P parent", got, miss)
	_, got = w.issues.Create(ctx, o, issue.CreateInput{ProjectID: &w.ylk.ID, ParentID: &w.pIssue.ID, Title: title})
	_, miss = w.issues.Create(ctx, o, issue.CreateInput{ProjectID: &w.ylk.ID, ParentID: &missing, Title: title})
	wantSameError(t, "Create in YLK under a P parent", got, miss)
	_, got = w.issues.Update(ctx, o, w.wIssue.ID, issue.Patch{ParentID: kit.Opt[uuid.UUID]{Set: true, Value: &w.pIssue.ID}})
	_, miss = w.issues.Update(ctx, o, w.wIssue.ID, issue.Patch{ParentID: kit.Opt[uuid.UUID]{Set: true, Value: &missing}})
	wantSameError(t, "Update parent to a P issue", got, miss)

	// Moving a hidden issue reads as moving a missing one; moving into a
	// hidden project as moving into a missing one.
	_, got = w.issues.Move(ctx, o, w.pIssue.ID, w.ylk.ID, nil)
	_, miss = w.issues.Move(ctx, o, missing, w.ylk.ID, nil)
	wantSameError(t, "Move a P issue", got, miss)
	_, got = w.issues.Move(ctx, o, w.wIssue.ID, w.p.ID, nil)
	_, miss = w.issues.Move(ctx, o, w.wIssue.ID, missing, nil)
	wantSameError(t, "Move into P", got, miss)

	// Nothing changed.
	for _, i := range []issue.Issue{w.pIssue, w.wIssue} {
		cur, err := w.issues.Get(as(w.users.Owner), i.ID.String())
		if err != nil || cur.ProjectID != i.ProjectID || cur.Title != i.Title || cur.ParentID != nil {
			t.Errorf("issue %s changed: %+v, %v", i.ID, cur, err)
		}
	}
}

func TestAssigneeMustSeePrivateProject(t *testing.T) {
	w := newPrivateWorld(t)
	ctx := context.Background()
	m := w.users.Member

	_, err := w.issues.Create(ctx, m, issue.CreateInput{ProjectID: &w.p.ID, Title: "x", AssigneeID: &w.outsider.ID})
	wantInputErr(t, "Create", err, "assigneeId", kit.ReasonNotMember)
	_, err = w.issues.Update(ctx, m, w.pIssue.ID, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &w.outsider.ID}})
	wantInputErr(t, "Update", err, "assigneeId", kit.ReasonNotMember)

	// The Admin sees every project, member or not.
	if _, err := w.issues.Create(ctx, m, issue.CreateInput{ProjectID: &w.p.ID, Title: "x", AssigneeID: &w.users.Admin.ID}); err != nil {
		t.Errorf("Create assigned to the Admin: %v", err)
	}
	if _, err := w.issues.Update(ctx, m, w.pIssue.ID, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &w.users.Admin.ID}}); err != nil {
		t.Errorf("Update assigned to the Admin: %v", err)
	}
	// In a workspace project anyone may be the assignee.
	if _, err := w.issues.Update(ctx, m, w.wIssue.ID, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &w.outsider.ID}}); err != nil {
		t.Errorf("Update in YLK assigned to the outsider: %v", err)
	}
}

func wantInputErr(t *testing.T, label string, err error, field string, reason kit.Reason) {
	t.Helper()
	var ie *kit.InputError
	if !errors.As(err, &ie) || ie.Field != field || ie.Reason != reason {
		t.Errorf("%s: err = %v, want %s %s", label, err, field, reason)
	}
}

func lastChange(t *testing.T, h []audit.Entry, field string) (audit.FieldChange, bool) {
	t.Helper()
	for i := len(h) - 1; i >= 0; i-- {
		for _, c := range h[i].Changes {
			if c.Field == field {
				return c, true
			}
		}
	}
	return audit.FieldChange{}, false
}

func TestMoveIntoPrivate(t *testing.T) {
	w := newPrivateWorld(t)
	ctx := context.Background()
	m := w.users.Member
	assign := func(id uuid.UUID, u account.User) {
		t.Helper()
		if _, err := w.issues.Update(ctx, m, id, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &u.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	assign(w.wIssue.ID, w.outsider)
	child := w.createInParent(t, w.wIssue.ID)
	assign(child.ID, w.users.Admin)
	grandchild := w.createInParent(t, child.ID)
	assign(grandchild.ID, w.outsider)
	if _, err := w.pool.Exec(ctx, `INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
		VALUES ($1, $2, 'assignee', true, now(), now())`, w.wIssue.ID, w.outsider.ID); err != nil {
		t.Fatal(err)
	}

	// The outsider cannot move into P: it reads as a missing project.
	_, got := w.issues.Move(ctx, w.outsider, w.wIssue.ID, w.p.ID, nil)
	_, miss := w.issues.Move(ctx, w.outsider, w.wIssue.ID, uuid.New(), nil)
	wantSameError(t, "outsider moves into P", got, miss)

	rec := recorded(t, w.env)
	moved, err := w.issues.Move(ctx, m, w.wIssue.ID, w.p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != w.p.ID || moved.AssigneeID != nil {
		t.Fatalf("moved = %+v, want in P without an assignee", moved)
	}
	owner := as(w.users.Owner)
	for _, c := range []struct {
		id       uuid.UUID
		assignee *uuid.UUID
	}{{w.wIssue.ID, nil}, {child.ID, &w.users.Admin.ID}, {grandchild.ID, nil}} {
		cur, err := w.issues.Get(owner, c.id.String())
		if err != nil {
			t.Fatal(err)
		}
		if cur.ProjectID != w.p.ID || !ptrEq(cur.AssigneeID, c.assignee) {
			t.Errorf("issue %s: project %s assignee %v, want P and %v", c.id, cur.ProjectID, cur.AssigneeID, c.assignee)
		}
		ch, ok := lastChange(t, w.history(t, c.id), "assigneeId")
		unassigned := ok && string(ch.To) == "null" && string(ch.From) == `"`+w.outsider.ID.String()+`"`
		if unassigned != (c.assignee == nil) {
			t.Errorf("issue %s: last assignee change %+v (found %v), want unassigned = %v", c.id, ch, ok, c.assignee == nil)
		}
	}
	// One change per moved issue; the unassigned ones carry the assignee.
	byID := map[uuid.UUID][]string{}
	for _, c := range rec.Events(t) {
		byID[c.EntityID] = append(byID[c.EntityID], string(c.Resource)+" "+string(c.Action))
		keys := eventtest.DiffKeys(c)
		wantAssignee := c.EntityID != child.ID
		if slices.Contains(keys, "assigneeId") != wantAssignee || !slices.Contains(keys, "projectId") {
			t.Errorf("change of %s: diff keys %v", c.EntityID, keys)
		}
	}
	for _, id := range []uuid.UUID{w.wIssue.ID, child.ID, grandchild.ID} {
		if len(byID[id]) != 1 {
			t.Errorf("changes of %s = %v, want one", id, byID[id])
		}
	}

	// The outsider's subscription stays (inert).
	var n int
	if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM issue_subscriptions WHERE issue_id = $1 AND user_id = $2`,
		w.wIssue.ID, w.outsider.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("subscriptions = %d, want 1", n)
	}
}

func ptrEq(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// A state of a project the actor cannot see answers like a missing state id;
// a member of that project still learns it is a state of another project.
func TestStateOfHiddenProjectReadsAsMissing(t *testing.T) {
	w := newPrivateWorld(t)
	ctx := context.Background()
	o := w.outsider
	other := w.project(t, "ANO")
	pState := w.pIssue.StateID
	missing := uuid.New()

	_, got := w.issues.Create(ctx, o, issue.CreateInput{ProjectID: &w.ylk.ID, StateID: &pState, Title: "t"})
	_, miss := w.issues.Create(ctx, o, issue.CreateInput{ProjectID: &w.ylk.ID, StateID: &missing, Title: "t"})
	wantSameError(t, "Create with a P state", got, miss)
	_, got = w.issues.Update(ctx, o, w.wIssue.ID, issue.Patch{StateID: &pState})
	_, miss = w.issues.Update(ctx, o, w.wIssue.ID, issue.Patch{StateID: &missing})
	wantSameError(t, "Update to a P state", got, miss)
	_, got = w.issues.Move(ctx, o, w.wIssue.ID, other.ID, &pState)
	_, miss = w.issues.Move(ctx, o, w.wIssue.ID, other.ID, &missing)
	wantSameError(t, "Move with a P state", got, miss)

	var ie *kit.InputError
	_, err := w.issues.Update(ctx, w.users.Member, w.wIssue.ID, issue.Patch{StateID: &pState})
	if !errors.As(err, &ie) || ie.Field != "stateId" || ie.Reason != kit.ReasonWrongProject {
		t.Errorf("member: Update to a P state = %v, want stateId wrong_project", err)
	}
}

// TestMovedOutIdentifierHidden: an issue moved from a private project into a
// workspace project is seen by everyone, but its identifiers from the private
// project (current and former key) resolve and search only for those who see
// that project.
func TestMovedOutIdentifierHidden(t *testing.T) {
	w := newPrivateWorld(t)
	moved, err := w.issues.Move(context.Background(), w.users.Owner, w.pIssue.ID, w.ylk.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	search := func(s string) issue.Filter { return issue.Filter{Search: &s} }
	for _, ref := range []string{"PRV-1", "OLD-1"} {
		if _, err := w.issues.Get(as(w.outsider), ref); !errors.Is(err, kit.ErrNotFound) {
			t.Errorf("outsider Get(%s) = %v, want not found", ref, err)
		}
		if got := listIDs(as(w.outsider), t, w.issues, search(ref)); slices.Contains(got, moved.ID) {
			t.Errorf("outsider search %s finds the moved issue", ref)
		}
		for name, u := range map[string]account.User{"member": w.users.Member, "admin": w.users.Admin} {
			got, err := w.issues.Get(as(u), ref)
			if err != nil || got.ID != moved.ID {
				t.Errorf("%s Get(%s) = %v, %v; want the moved issue", name, ref, got.ID, err)
			}
			if ids := listIDs(as(u), t, w.issues, search(ref)); !slices.Contains(ids, moved.ID) {
				t.Errorf("%s search %s = %v, want the moved issue", name, ref, ids)
			}
		}
	}
	// Its identifier in the workspace project resolves for everyone.
	if got, err := w.issues.Get(as(w.outsider), moved.Identifier); err != nil || got.ID != moved.ID {
		t.Errorf("outsider Get(%s) = %v, %v", moved.Identifier, got.ID, err)
	}
}
