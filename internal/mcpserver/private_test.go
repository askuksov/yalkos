package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/project"
)

// privateFix is a workspace project WEB and a private project PRV with a
// member of PRV and an outsider.
type privateFix struct {
	e        *env
	member   *mcp.ClientSession
	outsider *mcp.ClientSession
	ms       milestone.Milestone
}

func newPrivateFix(t *testing.T) privateFix {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	web := e.project(t, "WEB", "Web")
	prv := e.project(t, "PRV", "Hidden")
	visibility := string(access.Private)
	if _, err := e.deps.Projects.Update(ctx, e.users.Owner, prv.ID, project.UpdateInput{Visibility: &visibility}); err != nil {
		t.Fatal(err)
	}
	member := e.user(t, "Mem", "mem@example.com", account.RoleMember)
	if err := e.deps.Projects.AddMember(ctx, e.users.Owner, prv.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	out := e.user(t, "Out", "out@example.com", account.RoleMember)
	if _, err := e.deps.Projects.CreateState(ctx, e.users.Owner, prv.ID, project.StateInput{Name: "Vault", Type: project.Started, Color: "#336699"}); err != nil {
		t.Fatal(err)
	}
	ms := e.milestone(t, prv, milestone.CreateInput{Name: "Stealth"})
	e.issue(t, issue.CreateInput{ProjectID: &prv.ID, Title: "secret plans", MilestoneID: &ms.ID})
	e.issue(t, issue.CreateInput{ProjectID: &web.ID, Title: "public one"})
	return privateFix{
		e:        e,
		member:   e.client(t, e.key(t, member)),
		outsider: e.client(t, e.key(t, out)),
		ms:       ms,
	}
}

func TestMCPHidesPrivate(t *testing.T) {
	f := newPrivateFix(t)
	e := f.e

	// hidden and missing are the same call against the private object and
	// against one that does not exist; refs map the missing names back.
	missingID := uuid.NewString()
	refs := strings.NewReplacer("NOP", "PRV", missingID, f.ms.ID.String(), "Nowhere", "Vault")
	cases := []struct {
		tool            string
		hidden, missing map[string]any
	}{
		{"get_issue", map[string]any{"issue": "PRV-1"}, map[string]any{"issue": "NOP-1"}},
		{"list_comments", map[string]any{"issue": "PRV-1"}, map[string]any{"issue": "NOP-1"}},
		{"list_states", map[string]any{"project": "PRV"}, map[string]any{"project": "NOP"}},
		{"list_milestones", map[string]any{"project": "PRV"}, map[string]any{"project": "NOP"}},
		{"search_issues", map[string]any{"project": "PRV"}, map[string]any{"project": "NOP"}},
		{"search_issues", map[string]any{"parent": "PRV-1"}, map[string]any{"parent": "NOP-1"}},
		{"search_issues", map[string]any{"state": []string{"Vault"}}, map[string]any{"state": []string{"Nowhere"}}},
		{"search_issues", map[string]any{"milestone": f.ms.ID.String()}, map[string]any{"milestone": missingID}},
		{"search_issues", map[string]any{"project": "WEB", "milestone": f.ms.ID.String()}, map[string]any{"project": "WEB", "milestone": missingID}},
		{"create_issue", map[string]any{"project": "PRV", "title": "x"}, map[string]any{"project": "NOP", "title": "x"}},
		{"create_issue", map[string]any{"parent": "PRV-1", "title": "x"}, map[string]any{"parent": "NOP-1", "title": "x"}},
		{"update_issue", map[string]any{"issue": "PRV-1", "title": "x"}, map[string]any{"issue": "NOP-1", "title": "x"}},
		{"update_issue", map[string]any{"issue": "WEB-1", "state": "Vault"}, map[string]any{"issue": "WEB-1", "state": "Nowhere"}},
		{"update_issue", map[string]any{"issue": "WEB-1", "parent": "PRV-1"}, map[string]any{"issue": "WEB-1", "parent": "NOP-1"}},
		{"update_issue", map[string]any{"issue": "WEB-1", "milestone": f.ms.ID.String()}, map[string]any{"issue": "WEB-1", "milestone": missingID}},
		{"add_comment", map[string]any{"issue": "PRV-1", "body": "x"}, map[string]any{"issue": "NOP-1", "body": "x"}},
		{"create_milestone", map[string]any{"project": "PRV", "name": "x"}, map[string]any{"project": "NOP", "name": "x"}},
		{"update_milestone", map[string]any{"project": "PRV", "milestone": "Stealth"}, map[string]any{"project": "NOP", "milestone": "Stealth"}},
	}
	for _, c := range cases {
		hidden, hiddenErr := e.call(t, f.outsider, c.tool, c.hidden)
		missing, missingErr := e.call(t, f.outsider, c.tool, c.missing)
		if !hiddenErr || !missingErr {
			t.Errorf("%s %v: want tool errors, got %q and %q", c.tool, c.hidden, hidden, missing)
			continue
		}
		if got := refs.Replace(missing); hidden != got {
			t.Errorf("%s %v: hidden %q differs from missing %q", c.tool, c.hidden, hidden, got)
		}
	}

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_projects", map[string]any{"includeArchived": true}},
		{"search_issues", nil},
		{"search_issues", map[string]any{"query": "secret"}},
		{"search_issues", map[string]any{"query": "PRV-1"}},
	} {
		text, isErr := e.call(t, f.outsider, c.tool, c.args)
		if isErr {
			t.Errorf("%s %v: tool error %q", c.tool, c.args, text)
			continue
		}
		for _, secret := range []string{"PRV", "secret", "Hidden", "Stealth", "Vault"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s %v leaks %q: %s", c.tool, c.args, secret, text)
			}
		}
	}

	// The same reads answer a member, so the checks above are not vacuous.
	for _, c := range []struct {
		tool, want string
		args       map[string]any
	}{
		{"get_issue", "secret plans", map[string]any{"issue": "PRV-1"}},
		{"search_issues", "secret plans", map[string]any{"query": "secret"}},
		// No issue sits in Vault: the name only has to resolve.
		{"search_issues", `"totalCount":0`, map[string]any{"state": []string{"Vault"}}},
	} {
		text, isErr := e.call(t, f.member, c.tool, c.args)
		if isErr || !strings.Contains(text, c.want) {
			t.Errorf("member %s %v = %q, want %q", c.tool, c.args, text, c.want)
		}
	}
}

func TestMCPListsVisibility(t *testing.T) {
	f := newPrivateFix(t)
	var out struct {
		Projects []struct{ Key, Visibility string }
	}
	text, isErr := f.e.call(t, f.member, "list_projects", nil)
	if isErr {
		t.Fatalf("list_projects: %q", text)
	}
	decode(t, text, &out)
	got := map[string]string{}
	for _, p := range out.Projects {
		got[p.Key] = p.Visibility
	}
	if len(got) != 2 || got["PRV"] != "private" || got["WEB"] != "workspace" {
		t.Errorf("visibility = %v", got)
	}
}
