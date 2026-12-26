package plane

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// secretAlp makes the Plane project ALP secret, with Ann left out of its
// members and Bob leading its second module.
func secretAlp(t *testing.T, e *issueEnv) {
	t.Helper()
	var projects []any
	for _, p := range e.fake.paged["projects/"] {
		m := p.(map[string]any)
		if m["id"] == "p-alp" {
			c := make(map[string]any, len(m))
			for k, v := range m {
				c[k] = v
			}
			c["network"] = 0
			m = c
		}
		projects = append(projects, m)
	}
	e.fake.setPaged("projects/", projects...)
	e.fake.setPaged("projects/p-alp/members/", map[string]any{"id": "u-bot"}, map[string]any{"id": "u-bob"})
	var modules []any
	for _, md := range e.fake.paged["projects/p-alp/modules/"] {
		m := md.(map[string]any)
		if m["id"] == "md-alp-polish" {
			c := make(map[string]any, len(m))
			for k, v := range m {
				c[k] = v
			}
			c["lead"] = "u-bob"
			m = c
		}
		modules = append(modules, m)
	}
	e.fake.setPaged("projects/p-alp/modules/", modules...)
}

func TestImportDropsHiddenLead(t *testing.T) {
	ctx := context.Background()
	e := newIssueEnv(t)
	secretAlp(t, e)
	r := e.mustRunAll(t)

	lead := func(key, name string) *uuid.UUID {
		t.Helper()
		var l *uuid.UUID
		if err := e.pool.QueryRow(ctx, `SELECT m.lead_id FROM milestones m JOIN projects p ON p.id = m.project_id
			WHERE p.key = $1 AND m.name = $2`, key, name).Scan(&l); err != nil {
			t.Fatalf("%s %s: %v", key, name, err)
		}
		return l
	}
	if l := lead("ALP", "Launch"); l != nil {
		t.Errorf("ALP Launch lead = %v, want none: Ann cannot see the private project", *l)
	}
	if l := lead("ALP", "Polish"); l == nil || *l != e.userID(t, "bob@example.invalid") {
		t.Errorf("ALP Polish lead = %v, want Bob, a member", l)
	}
	if want := []string{"ALP: Launch"}; !slices.Equal(r.Dropped.HiddenLeads, want) {
		t.Errorf("hidden leads = %v, want %v", r.Dropped.HiddenLeads, want)
	}
	const line = "Milestone leads dropped (no access to the private project)"
	if text := reportText(t, r); !strings.Contains(text, line) {
		t.Errorf("summary lacks %q:\n%s", line, text)
	}
}
