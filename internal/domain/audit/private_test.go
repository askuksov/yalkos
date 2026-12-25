package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/testfx"
)

// as returns a context that reads for u.
func as(u account.User) context.Context {
	return access.WithViewer(context.Background(), access.Of(u))
}

func TestAuditNamesHidePrivate(t *testing.T) {
	pool, users, clock := testfx.New(t)
	ctx := context.Background()
	outsider := testfx.AddUser(t, pool, users.Owner, account.RoleMember)
	projects := project.New(pool, clock)
	issues := issue.New(pool, projects, clock)
	milestones := milestone.New(pool, projects, clock)
	log := audit.New(pool)

	w, err := projects.Create(ctx, users.Owner, project.CreateInput{Key: "WRK", Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := projects.Create(ctx, users.Owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.AddMember(ctx, users.Owner, p.ID, users.Member.ID); err != nil {
		t.Fatal(err)
	}
	m, err := milestones.Create(ctx, users.Member, p.ID, milestone.CreateInput{Name: "secret goal"})
	if err != nil {
		t.Fatal(err)
	}
	i, err := issues.Create(ctx, users.Member, issue.CreateInput{ProjectID: &p.ID, MilestoneID: &m.ID, Title: "moving out"})
	if err != nil {
		t.Fatal(err)
	}
	pStates, err := projects.States(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	hidden := map[uuid.UUID]bool{p.ID: true, m.ID: true}
	for _, s := range pStates {
		hidden[s.ID] = true
	}
	if _, err := issues.Move(ctx, users.Member, i.ID, w.ID, nil); err != nil {
		t.Fatal(err)
	}

	read := func(ctx context.Context) [][]audit.Entry {
		r, err := log.List(ctx, i.ID, page.Args{First: ptr(50)})
		if err != nil {
			t.Fatal(err)
		}
		many, err := log.ListMany(ctx, []uuid.UUID{i.ID}, page.Args{First: ptr(50)})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]uuid.UUID, len(r.Items))
		for n, e := range r.Items {
			ids[n] = e.ID
		}
		by, err := log.ByIDs(ctx, ids)
		if err != nil {
			t.Fatal(err)
		}
		return [][]audit.Entry{r.Items, many[i.ID].Items, by}
	}
	// seen collects, over every read, the names by id.
	seen := func(ctx context.Context) map[uuid.UUID][]audit.Name {
		out := map[uuid.UUID][]audit.Name{}
		for _, entries := range read(ctx) {
			for _, e := range entries {
				for _, n := range e.Names {
					out[n.ID] = append(out[n.ID], n)
				}
			}
		}
		return out
	}

	for name, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		names := seen(ctx)
		if len(names[p.ID]) == 0 || len(names[m.ID]) == 0 || len(names[w.ID]) == 0 {
			t.Fatalf("%s: history names = %v, want P, its milestone and W named", name, names)
		}
		label := false
		for id, ns := range names {
			for _, n := range ns {
				switch {
				case hidden[id] && (!n.Hidden || n.Name != "" || n.Type):
					t.Errorf("%s: name of %s = %+v, want hidden without a name", name, id, n)
				case !hidden[id] && (n.Hidden || n.Name == ""):
					t.Errorf("%s: name of %s = %+v, want it shown", name, id, n)
				}
				label = label || n.Type
			}
		}
		if !label {
			t.Errorf("%s: the type label is not named: labels are never hidden", name)
		}
		if got := names[w.ID][0].Name; got != "WRK" {
			t.Errorf("%s: W named %q, want WRK", name, got)
		}
		// Field changes do not carry the ids either.
		masked := 0
		for _, entries := range read(ctx) {
			for _, e := range entries {
				for _, c := range e.Changes {
					for _, raw := range [][]byte{c.From, c.To} {
						for id := range hidden {
							if strings.Contains(string(raw), id.String()) {
								t.Errorf("%s: change %s carries hidden id %s", name, c.Field, id)
							}
						}
					}
					if c.FromHidden {
						masked++
					}
				}
			}
		}
		if masked == 0 {
			t.Errorf("%s: no change reads as hidden", name)
		}
	}

	for name, u := range map[string]account.User{"member": users.Member, "admin": users.Admin} {
		names := seen(as(u))
		for id, ns := range names {
			for _, n := range ns {
				if n.Hidden || n.Name == "" {
					t.Errorf("%s: name of %s = %+v, want it shown", name, id, n)
				}
			}
		}
		if ns := names[p.ID]; len(ns) == 0 || ns[0].Name != "PRV" {
			t.Errorf("%s: P named %v, want PRV", name, ns)
		}
		if ns := names[m.ID]; len(ns) == 0 || ns[0].Name != "secret goal" {
			t.Errorf("%s: milestone named %v", name, ns)
		}
	}
}

// Names are hidden by the project stored with them, so they stay hidden after
// their row or project is deleted, and hide when a project turns private
// after the event; names stored without their project show only when a live
// row confirms them.
func TestAuditNamesFailClosed(t *testing.T) {
	pool, users, clock := testfx.New(t)
	ctx := context.Background()
	outsider := testfx.AddUser(t, pool, users.Owner, account.RoleMember)
	projects := project.New(pool, clock)
	issues := issue.New(pool, projects, clock)
	milestones := milestone.New(pool, projects, clock)
	log := audit.New(pool)

	newProject := func(key, visibility string) project.Project {
		p, err := projects.Create(ctx, users.Owner, project.CreateInput{Key: key, Name: key, Visibility: visibility})
		if err != nil {
			t.Fatal(err)
		}
		if err := projects.AddMember(ctx, users.Owner, p.ID, users.Member.ID); err != nil {
			t.Fatal(err)
		}
		return p
	}
	w := newProject("WRK", "")
	p := newProject("PRV", "private")
	gone := newProject("GON", "private")
	later := newProject("LTR", "")

	// i1: from P, in a state and a milestone of P that are deleted after the move.
	st, err := projects.CreateState(ctx, users.Owner, p.ID, project.StateInput{Name: "Secret state", Type: project.Started, Color: "#112233"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := milestones.Create(ctx, users.Member, p.ID, milestone.CreateInput{Name: "secret goal"})
	if err != nil {
		t.Fatal(err)
	}
	i1, err := issues.Create(ctx, users.Member, issue.CreateInput{ProjectID: &p.ID, StateID: &st.ID, MilestoneID: &m.ID, Title: "one"})
	if err != nil {
		t.Fatal(err)
	}
	// i2: from a private project deleted after the move.
	i2, err := issues.Create(ctx, users.Member, issue.CreateInput{ProjectID: &gone.ID, Title: "two"})
	if err != nil {
		t.Fatal(err)
	}
	// i3: from a workspace project made private after the move.
	i3, err := issues.Create(ctx, users.Member, issue.CreateInput{ProjectID: &later.ID, Title: "three"})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []issue.Issue{i1, i2, i3} {
		if _, err := issues.Move(ctx, users.Member, i.ID, w.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := projects.DeleteState(ctx, users.Owner, st.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := milestones.Delete(ctx, users.Member, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := projects.Delete(ctx, users.Owner, gone.ID, "GON"); err != nil {
		t.Fatal(err)
	}
	if _, err := projects.Update(ctx, users.Owner, later.ID, project.UpdateInput{Visibility: ptr("private")}); err != nil {
		t.Fatal(err)
	}

	// A legacy event (of an entity of its own) with names stored before kind
	// and project were.
	wStates, err := projects.States(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	var label uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT label_id FROM issue_labels WHERE issue_id = $1 LIMIT 1`, i1.ID).Scan(&label); err != nil {
		t.Fatal(err)
	}
	deleted, typeLabel, old := uuid.New(), uuid.New(), uuid.New()
	legacy := map[uuid.UUID]map[string]any{
		wStates[0].ID: {"name": wStates[0].Name}, // live, visible
		label:         {"name": "a label"},       // live label
		typeLabel:     {"name": "Bug", "type": true},
		p.ID:          {"name": "PRV"},  // live, hidden
		deleted:       {"name": "Gone"}, // no row
	}
	if _, err := pool.Exec(ctx, `INSERT INTO audit_events (entity_type, entity_id, action, changes, names, created_at)
		VALUES ('issue', $1, 'update', '{}', $2::jsonb, $3)`, old, legacy, clock()); err != nil {
		t.Fatal(err)
	}

	names := func(ctx context.Context, id uuid.UUID) map[uuid.UUID]audit.Name {
		r, err := log.List(ctx, id, page.Args{First: ptr(50)})
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]audit.Name{}
		for _, e := range r.Items {
			for _, n := range e.Names {
				if prev, ok := out[n.ID]; ok && prev != n {
					t.Errorf("name of %s differs between entries: %+v and %+v", n.ID, prev, n)
				}
				out[n.ID] = n
			}
		}
		return out
	}
	shown := func(t *testing.T, who string, ns map[uuid.UUID]audit.Name, id uuid.UUID, want string) {
		t.Helper()
		if n, ok := ns[id]; !ok || n.Hidden || n.Name != want {
			t.Errorf("%s: name of %s = %+v (present %v), want %q shown", who, id, n, ok, want)
		}
	}
	hidden := func(t *testing.T, who string, ns map[uuid.UUID]audit.Name, id uuid.UUID) {
		t.Helper()
		if n, ok := ns[id]; !ok || !n.Hidden || n.Name != "" {
			t.Errorf("%s: name of %s = %+v (present %v), want hidden", who, id, n, ok)
		}
	}

	for who, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		n1, n2, n3, nl := names(ctx, i1.ID), names(ctx, i2.ID), names(ctx, i3.ID), names(ctx, old)
		hidden(t, who, n1, st.ID)
		hidden(t, who, n1, m.ID)
		hidden(t, who, n1, p.ID)
		hidden(t, who, n2, gone.ID)
		hidden(t, who, n3, later.ID)
		shown(t, who, n1, w.ID, "WRK")
		hidden(t, who, nl, p.ID)
		hidden(t, who, nl, deleted)
		shown(t, who, nl, wStates[0].ID, wStates[0].Name)
		shown(t, who, nl, label, "a label")
		shown(t, who, nl, typeLabel, "Bug")
	}

	// The member of P and LTR sees what still exists; a deleted project reads
	// as one it cannot see. The Admin sees every stored name.
	member := as(users.Member)
	n1, n2, n3, nl := names(member, i1.ID), names(member, i2.ID), names(member, i3.ID), names(member, old)
	shown(t, "member", n1, st.ID, "Secret state")
	shown(t, "member", n1, m.ID, "secret goal")
	shown(t, "member", n1, p.ID, "PRV")
	shown(t, "member", n3, later.ID, "LTR")
	hidden(t, "member", n2, gone.ID)
	shown(t, "member", nl, p.ID, "PRV")
	hidden(t, "member", nl, deleted)
	shown(t, "member", nl, label, "a label")
	admin := as(users.Admin)
	n1, n2, n3, nl = names(admin, i1.ID), names(admin, i2.ID), names(admin, i3.ID), names(admin, old)
	shown(t, "admin", n1, st.ID, "Secret state")
	shown(t, "admin", n1, m.ID, "secret goal")
	shown(t, "admin", nl, deleted, "Gone")
	shown(t, "admin", n2, gone.ID, "GON")
	shown(t, "admin", n3, later.ID, "LTR")
}
