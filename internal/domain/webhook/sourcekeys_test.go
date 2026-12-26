package webhook

import (
	"slices"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/store/q"
)

// keptKeys are the issue history keys a move out of a private project keeps
// for webhooks not scoped to it, each with the reason its previous value
// tells nothing of that project.
var keptKeys = map[string]string{
	"title":       "the issue's own text; a move does not change it",
	"description": "the issue's own text; a move does not change it",
	"priority":    "the issue's own value; a move does not change it",
	"dueDate":     "the issue's own value; a move does not change it",
	"labelIds":    "labels are workspace-wide; a move does not change them",
	"sortOrder":   "a move does not change it",
}

// TestSourceKeysCoverIssueHistory fails when the issue history gains a key
// nobody decided on: its previous value would reach webhooks not scoped to the
// private project an issue left.
func TestSourceKeysCoverIssueHistory(t *testing.T) {
	keys := issue.CreatedEvent(q.Issue{}, "K", nil, nil).Changes
	if len(keys) == 0 {
		t.Fatal("issue history has no keys")
	}
	for k := range keys {
		_, kept := keptKeys[k]
		hidden := slices.Contains(sourceKeys, k)
		switch {
		case kept && hidden:
			t.Errorf("%q is both kept and hidden", k)
		case !kept && !hidden:
			t.Errorf("%q is neither in sourceKeys nor in keptKeys: decide whether its previous value names the project an issue left", k)
		}
	}
	for _, k := range sourceKeys {
		if _, ok := keys[k]; !ok {
			t.Errorf("sourceKeys has %q, which the issue history does not", k)
		}
	}
	for k := range keptKeys {
		if _, ok := keys[k]; !ok {
			t.Errorf("keptKeys has %q, which the issue history does not", k)
		}
	}
}
