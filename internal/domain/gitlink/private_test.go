package gitlink_test

import (
	"context"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/project"
)

// Incoming git events act for the workspace: a mention of an issue of a
// private project links it, though no user sent the event.
func TestGitMentionLinksPrivateIssue(t *testing.T) {
	h := newHookEnv(t)
	ctx := context.Background()
	p, err := h.projects.Create(ctx, h.users.Owner, project.CreateInput{Key: "PRV", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	i, err := h.issues.Create(ctx, h.users.Owner, issue.CreateInput{ProjectID: &p.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	h.send(t, "push", push(repo1, "prv-1-fix", "c2", commitOf("c1", "Fix PRV-1"), commitOf("c2", "Tidy")))
	wantLinks(t, h.links(t, "issue_id", i.ID), "branch prv-1-fix:branch", "commit c1:commit")
	wantLinks(t, h.eventStatuses(t), "processed")
}
