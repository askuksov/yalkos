package native_test

import (
	"context"
	"strings"
	"testing"
)

// privateFixture is a workspace with an Admin, a member M and an outsider O
// (both plain members) next to the Owner.
type privateFixture struct {
	s                  server
	owner, admin, m, o *client
	adminID, mID, oID  string
}

func newPrivateFixture(t *testing.T) privateFixture {
	t.Helper()
	s := newServer(t)
	owner := ownerBrowser(t, s)
	f := privateFixture{s: s, owner: owner}
	f.admin = userBrowser(t, s, owner, "ADMIN")
	f.m = userBrowser(t, s, owner, "MEMBER")
	f.o = userBrowser(t, s, owner, "MEMBER")
	f.adminID, f.mID, f.oID = viewerID(t, f.admin), viewerID(t, f.m), viewerID(t, f.o)
	return f
}

// createVisible creates a project with the given visibility (nil: omitted).
func createVisible(t *testing.T, c *client, key, name string, visibility any) gqlProject {
	t.Helper()
	in := map[string]any{"key": key, "name": name}
	if visibility != nil {
		in["visibility"] = visibility
	}
	var p gqlProject
	c.do(`mutation($in: CreateProjectInput!) { createProject(input: $in) { `+projectFields+` } }`,
		map[string]any{"in": in}).decode(t, "createProject", &p)
	return p
}

func addMember(t *testing.T, c *client, projectID, userID string) {
	t.Helper()
	c.do(`mutation($p: ID!, $u: ID!) { addProjectMember(projectId: $p, userId: $u) { id } }`,
		map[string]any{"p": projectID, "u": userID}).decode(t, "addProjectMember", &struct{}{})
}

func TestProjectVisibilityField(t *testing.T) {
	f := newPrivateFixture(t)
	var p struct {
		ID         string `json:"id"`
		Visibility string `json:"visibility"`
	}
	f.admin.do(`mutation { createProject(input: {key: "PRV", name: "Secret", visibility: PRIVATE}) { id visibility } }`, nil).
		decode(t, "createProject", &p)
	if p.Visibility != "PRIVATE" {
		t.Fatalf("created visibility = %q, want PRIVATE", p.Visibility)
	}
	var w struct {
		Visibility string `json:"visibility"`
	}
	f.admin.do(`mutation { createProject(input: {key: "WRK", name: "Work"}) { visibility } }`, nil).decode(t, "createProject", &w)
	if w.Visibility != "WORKSPACE" {
		t.Fatalf("default visibility = %q, want WORKSPACE", w.Visibility)
	}
	addMember(t, f.admin, p.ID, f.mID)

	for _, in := range []string{`{visibility: WORKSPACE}`, `{name: "Renamed"}`} {
		r := f.m.do(`mutation($id: ID!) { updateProject(id: $id, input: `+in+`) { id } }`, map[string]any{"id": p.ID})
		if r.code() != "FORBIDDEN" {
			t.Fatalf("member updateProject %s: %s", in, r.raw)
		}
	}
	var seen struct {
		Visibility string `json:"visibility"`
	}
	f.m.do(`query($id: String!) { project(id: $id) { visibility } }`, map[string]any{"id": p.ID}).decode(t, "project", &seen)
	if seen.Visibility != "PRIVATE" {
		t.Fatalf("member reads visibility %q", seen.Visibility)
	}
	for _, ref := range []string{p.ID, "PRV"} {
		r := f.o.do(`query($id: String!) { project(id: $id) { id } }`, map[string]any{"id": ref})
		if r.code() != "NOT_FOUND" {
			t.Fatalf("outsider project(%s): %s", ref, r.raw)
		}
	}

	r := f.admin.do(`mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`,
		map[string]any{"in": map[string]any{"projectId": p.ID, "title": "for O", "assigneeId": f.oID}})
	if r.code() != "INVALID_INPUT" || r.field() != "assigneeId" || r.reason() != "not_member" {
		t.Fatalf("assignee who cannot see the project: %s", r.raw)
	}

	f.admin.do(`mutation($id: ID!) { updateProject(id: $id, input: {visibility: WORKSPACE}) { visibility } }`, map[string]any{"id": p.ID}).
		decode(t, "updateProject", &seen)
	if seen.Visibility != "WORKSPACE" {
		t.Fatalf("after update visibility = %q", seen.Visibility)
	}
	if r := f.o.do(`query($id: String!) { project(id: $id) { id } }`, map[string]any{"id": p.ID}); len(r.Errors) > 0 {
		t.Fatalf("outsider reads a workspace project: %s", r.raw)
	}
	if r := f.admin.do(`mutation($id: ID!) { updateProject(id: $id, input: {visibility: null}) { id } }`, map[string]any{"id": p.ID}); r.code() != "INVALID_INPUT" || r.field() != "visibility" {
		t.Fatalf("null visibility: %s", r.raw)
	}
}

func TestLeavePrivateProject(t *testing.T) {
	f := newPrivateFixture(t)
	p := createVisible(t, f.admin, "PRV", "Secret", "PRIVATE")
	addMember(t, f.admin, p.ID, f.mID)

	var left struct {
		ID       string `json:"id"`
		Key      string `json:"key"`
		IsMember bool   `json:"isMember"`
	}
	f.m.do(`mutation($p: ID!, $u: ID!) { removeProjectMember(projectId: $p, userId: $u) { id key isMember } }`,
		map[string]any{"p": p.ID, "u": f.mID}).decode(t, "removeProjectMember", &left)
	if left.ID != p.ID || left.Key != "PRV" || left.IsMember {
		t.Fatalf("leave = %+v, want the project with isMember false", left)
	}
	if r := f.m.do(`query($id: String!) { project(id: $id) { id } }`, map[string]any{"id": p.ID}); r.code() != "NOT_FOUND" {
		t.Fatalf("after leaving: %s", r.raw)
	}
	// Leaving again is a write into a project M no longer sees.
	r := f.m.do(`mutation($p: ID!, $u: ID!) { removeProjectMember(projectId: $p, userId: $u) { id } }`, map[string]any{"p": p.ID, "u": f.mID})
	if r.code() != "NOT_FOUND" {
		t.Fatalf("leave again: %s", r.raw)
	}
}

type impact struct {
	UsersLosingAccess     int `json:"usersLosingAccess"`
	IssuesUnassigned      int `json:"issuesUnassigned"`
	MilestonesLeadCleared int `json:"milestonesLeadCleared"`
}

func accessImpact(t *testing.T, c *client, projectID, args string) (impact, result) {
	t.Helper()
	r := c.do(`query($id: String!) { project(id: $id) { accessImpact`+args+` { usersLosingAccess issuesUnassigned milestonesLeadCleared } } }`,
		map[string]any{"id": projectID})
	var got struct {
		AccessImpact impact `json:"accessImpact"`
	}
	if len(r.Errors) == 0 {
		r.decode(t, "project", &got)
	}
	return got.AccessImpact, r
}

func TestAccessImpact(t *testing.T) {
	f := newPrivateFixture(t)
	w := createVisible(t, f.admin, "WRK", "Work", nil)
	addMember(t, f.admin, w.ID, f.mID)
	for range 3 {
		createIssue(t, f.admin, map[string]any{"projectId": w.ID, "title": "for O", "assigneeId": f.oID})
	}
	createIssue(t, f.admin, map[string]any{"projectId": w.ID, "title": "for M", "assigneeId": f.mID})
	createMilestone(t, f.admin, w.ID, map[string]any{"name": "led by O", "leadId": f.oID})
	createMilestone(t, f.admin, w.ID, map[string]any{"name": "led by M", "leadId": f.mID})

	for name, c := range map[string]*client{"owner": f.owner, "admin": f.admin} {
		got, r := accessImpact(t, c, w.ID, `(visibility: PRIVATE)`)
		if len(r.Errors) > 0 || got != (impact{1, 3, 1}) {
			t.Fatalf("%s: make private impact = %+v (%s), want 1 user, 3 issues, 1 milestone", name, got, r.raw)
		}
	}
	if got, r := accessImpact(t, f.admin, w.ID, `(visibility: WORKSPACE)`); len(r.Errors) > 0 || got != (impact{}) {
		t.Fatalf("no change: %+v (%s)", got, r.raw)
	}
	if got, r := accessImpact(t, f.admin, w.ID, `(removeUserId: "`+f.mID+`")`); len(r.Errors) > 0 || got != (impact{}) {
		t.Fatalf("removing from a workspace project takes nothing: %+v (%s)", got, r.raw)
	}
	if _, r := accessImpact(t, f.m, w.ID, `(visibility: PRIVATE)`); r.code() != "FORBIDDEN" {
		t.Fatalf("member asks for the make-private impact: %s", r.raw)
	}
	if _, r := accessImpact(t, f.o, w.ID, `(removeUserId: "`+f.mID+`")`); r.code() != "FORBIDDEN" {
		t.Fatalf("non-member asks for a removal impact: %s", r.raw)
	}

	p := createVisible(t, f.admin, "PRV", "Secret", "PRIVATE")
	addMember(t, f.admin, p.ID, f.mID)
	for range 2 {
		createIssue(t, f.admin, map[string]any{"projectId": p.ID, "title": "for M", "assigneeId": f.mID})
	}
	createIssue(t, f.admin, map[string]any{"projectId": p.ID, "title": "for Admin", "assigneeId": f.adminID})
	createMilestone(t, f.admin, p.ID, map[string]any{"name": "led by M", "leadId": f.mID})
	for name, c := range map[string]*client{"admin": f.admin, "member": f.m} {
		got, r := accessImpact(t, c, p.ID, `(removeUserId: "`+f.mID+`")`)
		if len(r.Errors) > 0 || got != (impact{1, 2, 1}) {
			t.Fatalf("%s: remove M impact = %+v (%s), want 1 user, 2 issues, 1 milestone", name, got, r.raw)
		}
	}
	if got, r := accessImpact(t, f.admin, p.ID, `(removeUserId: "`+f.adminID+`")`); len(r.Errors) > 0 || got != (impact{}) {
		t.Fatalf("an Admin who leaves still sees it: %+v (%s)", got, r.raw)
	}
	if got, r := accessImpact(t, f.admin, p.ID, `(visibility: WORKSPACE)`); len(r.Errors) > 0 || got != (impact{}) {
		t.Fatalf("make visible: %+v (%s)", got, r.raw)
	}
	if _, r := accessImpact(t, f.o, p.ID, `(removeUserId: "`+f.mID+`")`); r.code() != "NOT_FOUND" {
		t.Fatalf("outsider asks about a hidden project: %s", r.raw)
	}
	if _, r := accessImpact(t, f.admin, p.ID, `(removeUserId: "nope")`); r.code() != "INVALID_INPUT" || r.field() != "removeUserId" {
		t.Fatalf("bad removeUserId: %s", r.raw)
	}
}

type moveImpact struct {
	Unassigned []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"unassigned"`
	FollowersLosingAccess int `json:"followersLosingAccess"`
}

func issueMoveImpact(t *testing.T, c *client, issueID, projectID string) (moveImpact, result) {
	t.Helper()
	r := c.do(`query($i: ID!, $p: ID!) { issueMoveImpact(issueId: $i, projectId: $p) { unassigned { id name } followersLosingAccess } }`,
		map[string]any{"i": issueID, "p": projectID})
	var got moveImpact
	if len(r.Errors) == 0 {
		r.decode(t, "issueMoveImpact", &got)
	}
	return got, r
}

// sameError reports whether a and b fail with the same code, message, field
// and reason.
func sameError(a, b result) bool {
	if len(a.Errors) == 0 || len(b.Errors) == 0 {
		return false
	}
	return a.Errors[0].Message == b.Errors[0].Message && a.code() == b.code() && a.field() == b.field() && a.reason() == b.reason()
}

func TestIssueMoveImpact(t *testing.T) {
	f := newPrivateFixture(t)
	o2 := userBrowser(t, f.s, f.owner, "MEMBER")
	o3 := userBrowser(t, f.s, f.owner, "MEMBER")
	o2ID := viewerID(t, o2)
	w := createVisible(t, f.admin, "WRK", "Work", nil)
	w2 := createVisible(t, f.admin, "WRT", "Work two", nil)
	p := createVisible(t, f.admin, "PRV", "Secret", "PRIVATE")
	addMember(t, f.admin, p.ID, f.mID)
	follow := func(c *client, issueID string) {
		t.Helper()
		c.do(`mutation($i: ID!) { subscribeToIssue(issueId: $i) { id } }`, map[string]any{"i": issueID}).decode(t, "subscribeToIssue", &struct{}{})
	}
	// The parent is assigned to O, followed by O and M; its sub-issues move
	// with it: one assigned to O2 and followed by O3 and O, one to O again.
	i := createIssue(t, f.admin, map[string]any{"projectId": w.ID, "title": "moving", "assigneeId": f.oID})
	sub := createIssue(t, f.admin, map[string]any{"parentId": i.ID, "title": "sub", "assigneeId": o2ID})
	createIssue(t, f.admin, map[string]any{"parentId": sub.ID, "title": "sub of sub", "assigneeId": f.oID})
	follow(f.o, i.ID)
	follow(f.m, i.ID)
	follow(o3, sub.ID)
	follow(f.o, sub.ID)

	got, r := issueMoveImpact(t, f.m, i.ID, p.ID)
	ids := map[string]bool{}
	for _, u := range got.Unassigned {
		ids[u.ID] = true
	}
	if len(r.Errors) > 0 || len(got.Unassigned) != 2 || !ids[f.oID] || !ids[o2ID] || got.FollowersLosingAccess != 1 {
		t.Fatalf("move into P = %s, want O and O2 unassigned, 1 other follower (O3)", r.raw)
	}
	if a, b := got.Unassigned[0], got.Unassigned[1]; a.Name > b.Name || a.Name == b.Name && a.ID > b.ID {
		t.Fatalf("unassigned not by name: %s", r.raw)
	}
	got, r = issueMoveImpact(t, f.m, sub.ID, p.ID)
	if len(r.Errors) > 0 || len(got.Unassigned) != 2 || got.FollowersLosingAccess != 1 {
		t.Fatalf("move the sub-issue into P = %s, want O2 and O unassigned, O3 losing access", r.raw)
	}
	got, r = issueMoveImpact(t, f.m, i.ID, w2.ID)
	if len(r.Errors) > 0 || len(got.Unassigned) != 0 || got.FollowersLosingAccess != 0 {
		t.Fatalf("move into a workspace project = %s, want nothing lost", r.raw)
	}

	hiddenTarget := func() result { _, r := issueMoveImpact(t, f.o, i.ID, p.ID); return r }()
	if hiddenTarget.code() != "NOT_FOUND" {
		t.Fatalf("outsider, hidden target: %s", hiddenTarget.raw)
	}
	if _, r := issueMoveImpact(t, f.o, i.ID, "0193f1a2-0000-7000-8000-000000000000"); !sameError(r, hiddenTarget) {
		t.Fatalf("missing target %s differs from hidden target %s", r.raw, hiddenTarget.raw)
	}
	hidden := createIssue(t, f.admin, map[string]any{"projectId": p.ID, "title": "secret"})
	if _, r := issueMoveImpact(t, f.o, hidden.ID, w.ID); r.code() != "NOT_FOUND" {
		t.Fatalf("outsider, hidden issue: %s", r.raw)
	}
	if _, r := issueMoveImpact(t, f.m, "nope", w.ID); r.code() != "INVALID_INPUT" || r.field() != "issueId" {
		t.Fatalf("bad issueId: %s", r.raw)
	}

	f.admin.do(`mutation($id: ID!) { archiveProject(id: $id) { id } }`, map[string]any{"id": w2.ID}).decode(t, "archiveProject", &struct{}{})
	_, impactErr := issueMoveImpact(t, f.m, i.ID, w2.ID)
	moveErr := f.m.do(`mutation($id: ID!, $p: ID!) { moveIssue(id: $id, projectId: $p) { id } }`, map[string]any{"id": i.ID, "p": w2.ID})
	if !sameError(impactErr, moveErr) || impactErr.reason() != "archived" {
		t.Fatalf("archived target: impact %s, move %s; want the same refusal", impactErr.raw, moveErr.raw)
	}
}

type hiddenName struct {
	ID     *string `json:"id"`
	Name   *string `json:"name"`
	Type   bool    `json:"type"`
	Hidden bool    `json:"hidden"`
}

type hiddenEntry struct {
	Changes []struct {
		Field      string  `json:"field"`
		From       *string `json:"from"`
		To         *string `json:"to"`
		FromHidden bool    `json:"fromHidden"`
		ToHidden   bool    `json:"toHidden"`
	} `json:"changes"`
	Names []hiddenName `json:"names"`
}

const hiddenHistory = `query($id: String!) { issue(id: $id) {
  history { nodes { changes { field from to fromHidden toHidden } names { id name type hidden } } }
  timeline { nodes { ... on HistoryEntry { changes { field from to fromHidden toHidden } names { id name type hidden } } } }
} }`

func TestHistoryHiddenNames(t *testing.T) {
	f := newPrivateFixture(t)
	w := createVisible(t, f.admin, "WRK", "Work", nil)
	p := createVisible(t, f.admin, "PRV", "Secret", "PRIVATE")
	addMember(t, f.admin, p.ID, f.mID)
	goal := createMilestone(t, f.m, p.ID, map[string]any{"name": "Hush goal"})
	parent := createIssue(t, f.m, map[string]any{"projectId": p.ID, "title": "hush parent"})
	i := createIssue(t, f.m, map[string]any{"projectId": p.ID, "title": "moving out", "milestoneId": goal.ID, "parentId": parent.ID})
	f.m.do(`mutation($id: ID!) { updateIssue(id: $id, input: {stateId: "`+stateID(p, "In Progress")+`"}) { id } }`,
		map[string]any{"id": i.ID}).decode(t, "updateIssue", &struct{}{})
	f.m.do(`mutation($id: ID!, $p: ID!) { moveIssue(id: $id, projectId: $p) { id } }`,
		map[string]any{"id": i.ID, "p": w.ID}).decode(t, "moveIssue", &struct{}{})
	// An entry from before names were stored, naming a state of P.
	if _, err := f.s.pool.Exec(context.Background(), `INSERT INTO audit_events (entity_type, entity_id, project_id, action, changes, created_at)
		VALUES ('issue', $1, $2, 'update', jsonb_build_object('stateId', jsonb_build_object('from', $3::text, 'to', $4::text)), now())`,
		i.ID, p.ID, stateID(p, "Todo"), stateID(p, "Done")); err != nil {
		t.Fatal(err)
	}

	// i is PRV-2 in P and WRK-1 in W: its old number is hidden with P.
	secrets := []string{p.ID, "PRV", "Secret", goal.ID, "Hush goal", parent.ID, "hush parent", `"from":"2"`}
	for _, st := range p.States {
		secrets = append(secrets, st.ID)
	}

	r := f.o.do(hiddenHistory, map[string]any{"id": i.ID})
	if len(r.Errors) > 0 {
		t.Fatalf("outsider history: %s", r.raw)
	}
	for _, s := range secrets {
		if strings.Contains(r.raw, s) {
			t.Errorf("outsider's history names %q: %s", s, r.raw)
		}
	}
	var got struct {
		History struct {
			Nodes []hiddenEntry `json:"nodes"`
		} `json:"history"`
		Timeline struct {
			Nodes []hiddenEntry `json:"nodes"`
		} `json:"timeline"`
	}
	r.decode(t, "issue", &got)
	for name, entries := range map[string][]hiddenEntry{"history": got.History.Nodes, "timeline": got.Timeline.Nodes} {
		hiddenNames, movedFromHidden, legacyHidden := 0, false, false
		for _, e := range entries {
			for _, n := range e.Names {
				if n.Hidden {
					hiddenNames++
					if n.ID != nil || n.Name != nil || n.Type {
						t.Errorf("%s: hidden name %+v carries an id or a name", name, n)
					}
				} else if n.ID == nil || n.Name == nil {
					t.Errorf("%s: shown name %+v without id or name", name, n)
				}
			}
			for _, c := range e.Changes {
				if c.FromHidden && c.From != nil || c.ToHidden && c.To != nil {
					t.Errorf("%s: hidden change value kept: %+v", name, c)
				}
				if c.Field == "projectId" && c.FromHidden && c.To != nil && *c.To == `"`+w.ID+`"` && !c.ToHidden {
					movedFromHidden = true
					for _, n := range e.Changes {
						if n.Field == "number" && (!n.FromHidden || n.From != nil || n.To == nil || *n.To != "1") {
							t.Errorf("%s: number change of the move = %+v, want from hidden, to 1", name, n)
						}
					}
				}
				if c.Field == "stateId" && len(e.Names) == 0 && c.FromHidden && c.ToHidden {
					legacyHidden = true
				}
			}
		}
		if hiddenNames == 0 || !movedFromHidden || !legacyHidden {
			t.Errorf("%s: hidden names %d, move from hidden %v, legacy entry hidden %v; want all", name, hiddenNames, movedFromHidden, legacyHidden)
		}
	}

	// M still sees P: everything is named.
	r = f.m.do(hiddenHistory, map[string]any{"id": i.ID})
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"PRV"`) || !strings.Contains(r.raw, "Hush goal") || !strings.Contains(r.raw, p.ID) || strings.Contains(r.raw, `"hidden":true`) {
		t.Fatalf("member history: %s", r.raw)
	}
}
