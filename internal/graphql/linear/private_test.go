package linear_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/project"
)

// privateEnv: the private team SEC with member Mia and the workspace team
// PUB; Oscar is in neither. Mia created one issue in each team and is its
// assignee.
type privateEnv struct {
	*env
	sec, pub       project.Project
	mia, oscar     account.User
	miaKey, osKey  string
	secIss, pubIss issue.Issue
}

func newPrivateEnv(t *testing.T) privateEnv {
	t.Helper()
	ctx := context.Background()
	e := newEnv(t)
	f := privateEnv{env: e}
	var err error
	f.sec, err = e.deps.Projects.Create(ctx, e.owner, project.CreateInput{Key: "SEC", Name: "Secret", Visibility: string(access.Private)})
	if err != nil {
		t.Fatal(err)
	}
	f.pub = e.project(t, "PUB", "Public")
	f.mia = e.user(t, "Mia", "", account.RoleMember)
	f.oscar = e.user(t, "Oscar", "", account.RoleMember)
	if err := e.deps.Projects.AddMember(ctx, e.owner, f.sec.ID, f.mia.ID); err != nil {
		t.Fatal(err)
	}
	f.miaKey, f.osKey = "Bearer "+e.key(t, f.mia), "Bearer "+e.key(t, f.oscar)
	create := func(p project.Project, title string) issue.Issue {
		i, err := e.deps.Issues.Create(ctx, f.mia, issue.CreateInput{ProjectID: &p.ID, Title: title, AssigneeID: &f.mia.ID})
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	f.secIss, f.pubIss = create(f.sec, "secret"), create(f.pub, "public")
	return f
}

// sortedKeys returns the team keys in key order.
func sortedKeys(nodes []teamNode) []string {
	out := teamKeys(nodes)
	slices.Sort(out)
	return out
}

type privateTeam struct {
	ID, Key, Visibility           string
	Private                       bool
	ViewerMembership              *struct{ ID string }
	ViewerCanJoin, ViewerCanLeave bool
	AllMembersCanJoin             *bool
	IssueCount                    int
}

const privateTeamQuery = `query($id: String!) { team(id: $id) { id key visibility private viewerMembership { id }
	viewerCanJoin viewerCanLeave allMembersCanJoin issueCount } }`

func TestPrivateTeamFields(t *testing.T) {
	f := newPrivateEnv(t)

	var out struct{ Team privateTeam }
	f.gql(t, f.miaKey, privateTeamQuery, map[string]any{"id": "SEC"}).ok(t, &out)
	tm := out.Team
	if tm.ID != f.sec.ID.String() || !tm.Private || tm.Visibility != "private" || tm.ViewerMembership == nil ||
		tm.ViewerMembership.ID != f.sec.ID.String()+":"+f.mia.ID.String() || tm.ViewerCanJoin || !tm.ViewerCanLeave ||
		tm.AllMembersCanJoin == nil || *tm.AllMembersCanJoin || tm.IssueCount != 1 {
		t.Fatalf("member's private team = %+v", tm)
	}

	// The workspace team: public, joinable by the outsider.
	out.Team = privateTeam{}
	f.gql(t, f.osKey, privateTeamQuery, map[string]any{"id": "PUB"}).ok(t, &out)
	tm = out.Team
	if tm.Private || tm.Visibility != "public" || tm.ViewerMembership != nil || !tm.ViewerCanJoin || tm.ViewerCanLeave ||
		tm.AllMembersCanJoin == nil || !*tm.AllMembersCanJoin {
		t.Fatalf("outsider's workspace team = %+v", tm)
	}

	// The Owner and an Admin who are not members see the private team and
	// may join it.
	if err := f.deps.Projects.RemoveMember(context.Background(), f.owner, f.sec.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	ada := f.user(t, "Ada", "", account.RoleAdmin)
	for name, key := range map[string]string{"owner": f.ownerKey, "admin": "Bearer " + f.key(t, ada)} {
		out.Team = privateTeam{}
		f.gql(t, key, privateTeamQuery, map[string]any{"id": "SEC"}).ok(t, &out)
		tm = out.Team
		if !tm.Private || tm.ViewerMembership != nil || !tm.ViewerCanJoin || tm.ViewerCanLeave {
			t.Fatalf("non-member %s's private team = %+v", name, tm)
		}
	}

	// The outsider: the private team reads exactly like a missing one, by
	// key and by id.
	for _, ref := range []string{"SEC", f.sec.ID.String(), uuid.NewString()} {
		f.gql(t, f.osKey, privateTeamQuery, map[string]any{"id": ref}).fails(t).want(t, "NOT_FOUND", "invalid input", "Team not found", "")
	}
	var list struct {
		Teams struct{ Nodes []teamNode }
	}
	f.gql(t, f.osKey, `{ teams { nodes { key } } }`, nil).ok(t, &list)
	if got := sortedKeys(list.Teams.Nodes); !slices.Equal(got, []string{"PUB"}) {
		t.Fatalf("outsider's teams = %v", got)
	}
	f.gql(t, f.miaKey, `{ teams { nodes { key } } }`, nil).ok(t, &list)
	if got := sortedKeys(list.Teams.Nodes); !slices.Equal(got, []string{"PUB", "SEC"}) {
		t.Fatalf("member's teams = %v", got)
	}
}

// An archived team is read-only: nobody may join or leave it.
func TestArchivedTeamMembershipActions(t *testing.T) {
	f := newPrivateEnv(t)
	ctx := context.Background()
	if err := f.deps.Projects.RemoveMember(ctx, f.owner, f.sec.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []project.Project{f.sec, f.pub} {
		if _, err := f.deps.Projects.SetArchived(ctx, f.owner, p.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ label, key, team string }{
		{"member of the private team", f.miaKey, "SEC"},
		{"non-member owner of the private team", f.ownerKey, "SEC"},
		{"member of the workspace team", f.ownerKey, "PUB"},
		{"non-member of the workspace team", f.osKey, "PUB"},
	} {
		var out struct{ Team privateTeam }
		f.gql(t, c.key, privateTeamQuery, map[string]any{"id": c.team}).ok(t, &out)
		if out.Team.Key != c.team || out.Team.ViewerCanJoin || out.Team.ViewerCanLeave {
			t.Errorf("%s: archived team = %+v", c.label, out.Team)
		}
	}
}

func TestOrganizationCountsSkipPrivate(t *testing.T) {
	f := newPrivateEnv(t)
	q := `{ organization { createdIssueCount teams { nodes { key } } } }`
	cases := []struct {
		name, key string
		count     int
		teams     []string
	}{
		{"outsider", f.osKey, 1, []string{"PUB"}},
		{"member", f.miaKey, 2, []string{"PUB", "SEC"}},
		{"owner", f.ownerKey, 2, []string{"PUB", "SEC"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out struct {
				Organization struct {
					CreatedIssueCount int
					Teams             struct{ Nodes []teamNode }
				}
			}
			f.gql(t, c.key, q, nil).ok(t, &out)
			o := out.Organization
			if got := sortedKeys(o.Teams.Nodes); o.CreatedIssueCount != c.count || !slices.Equal(got, c.teams) {
				t.Fatalf("organization = %d issues, teams %v; want %d, %v", o.CreatedIssueCount, got, c.count, c.teams)
			}
		})
	}
}

func TestUserCountsSkipPrivate(t *testing.T) {
	f := newPrivateEnv(t)
	q := `query($id: String!) { user(id: $id) { createdIssueCount assignedIssues { nodes { id } } } }`
	cases := []struct {
		name, key string
		issues    []string
	}{
		{"outsider", f.osKey, []string{f.pubIss.ID.String()}},
		{"member", f.miaKey, []string{f.pubIss.ID.String(), f.secIss.ID.String()}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out struct {
				User struct {
					CreatedIssueCount int
					AssignedIssues    struct{ Nodes []struct{ ID string } }
				}
			}
			f.gql(t, c.key, q, map[string]any{"id": f.mia.ID.String()}).ok(t, &out)
			var got []string
			for _, n := range out.User.AssignedIssues.Nodes {
				got = append(got, n.ID)
			}
			slices.Sort(got)
			want := slices.Sorted(slices.Values(c.issues))
			if out.User.CreatedIssueCount != len(c.issues) || !slices.Equal(got, want) {
				t.Fatalf("user = %d created, assigned %v; want %d, %v", out.User.CreatedIssueCount, got, len(c.issues), want)
			}
		})
	}
}

// TestPrivateReadsHidden: every Linear read of the private team's issues,
// comments, projects and states gives the outsider nothing, and the member
// everything.
func TestPrivateReadsHidden(t *testing.T) {
	f := newPrivateEnv(t)
	ctx := context.Background()
	c, err := f.deps.Comments.Create(ctx, f.mia, f.secIss.ID, "secret note", nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.deps.Milestones.Create(ctx, f.mia, f.sec.ID, milestone.CreateInput{Name: "Secret goals"})
	if err != nil {
		t.Fatal(err)
	}
	var br struct{ Issue struct{ BranchName string } }
	f.gql(t, f.miaKey, `query($id: String!) { issue(id: $id) { branchName } }`, map[string]any{"id": f.secIss.ID.String()}).ok(t, &br)

	type lists struct {
		Issues       struct{ Nodes []struct{ ID string } }
		SearchIssues struct {
			TotalCount int
			Nodes      []struct{ ID string }
		}
		IssueSearch    struct{ Nodes []struct{ ID string } }
		Projects       struct{ Nodes []struct{ ID string } }
		WorkflowStates struct {
			Nodes []struct{ Team struct{ Key string } }
		}
		Branch *struct{ ID string }
	}
	q := `query($b: String!) {
		issues { nodes { id } }
		searchIssues(term: "secret") { totalCount nodes { id } }
		issueSearch(query: "secret") { nodes { id } }
		projects { nodes { id } }
		workflowStates { nodes { team { key } } }
		branch: issueVcsBranchSearch(branchName: $b) { id } }`
	vars := map[string]any{"b": br.Issue.BranchName}
	has := func(nodes []struct{ ID string }, id string) bool {
		return slices.ContainsFunc(nodes, func(n struct{ ID string }) bool { return n.ID == id })
	}
	secStates := func(l lists) bool {
		return slices.ContainsFunc(l.WorkflowStates.Nodes, func(n struct{ Team struct{ Key string } }) bool { return n.Team.Key == "SEC" })
	}

	var o lists
	f.gql(t, f.osKey, q, vars).ok(t, &o)
	if has(o.Issues.Nodes, f.secIss.ID.String()) || !has(o.Issues.Nodes, f.pubIss.ID.String()) ||
		o.SearchIssues.TotalCount != 0 || len(o.SearchIssues.Nodes) != 0 || len(o.IssueSearch.Nodes) != 0 ||
		has(o.Projects.Nodes, m.ID.String()) || secStates(o) || o.Branch != nil {
		t.Fatalf("outsider reads = %+v", o)
	}
	var mm lists
	f.gql(t, f.miaKey, q, vars).ok(t, &mm)
	if !has(mm.Issues.Nodes, f.secIss.ID.String()) || mm.SearchIssues.TotalCount != 1 || !has(mm.SearchIssues.Nodes, f.secIss.ID.String()) ||
		!has(mm.IssueSearch.Nodes, f.secIss.ID.String()) || !has(mm.Projects.Nodes, m.ID.String()) || !secStates(mm) ||
		mm.Branch == nil || mm.Branch.ID != f.secIss.ID.String() {
		t.Fatalf("member reads = %+v", mm)
	}

	// One entity by id: hidden reads like missing.
	one := []struct{ query, id, msg string }{
		{`query($id: String!) { issue(id: $id) { id } }`, f.secIss.ID.String(), "Issue not found"},
		{`query($id: String!) { issue(id: $id) { id } }`, "SEC-1", "Issue not found"},
		{`query($id: String) { comment(id: $id) { id } }`, c.ID.String(), "Comment not found"},
		{`query($id: String!) { project(id: $id) { id } }`, m.ID.String(), "Project not found"},
	}
	for _, x := range one {
		f.gql(t, f.osKey, x.query, map[string]any{"id": x.id}).fails(t).want(t, "NOT_FOUND", "invalid input", x.msg, "")
		f.gql(t, f.miaKey, x.query, map[string]any{"id": x.id}).ok(t, nil)
	}
}
