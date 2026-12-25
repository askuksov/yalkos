package attachment_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/testfx"
)

// as returns a context that reads for u.
func as(u account.User) context.Context {
	return access.WithViewer(context.Background(), access.Of(u))
}

func TestOpenAttachmentOfPrivate(t *testing.T) {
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
	pIssue, err := e.issues.Create(ctx, e.users.Member, issue.CreateInput{ProjectID: &p.ID, Title: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	secret := e.upload(t, e.users.Member, "secret.txt", "secret", &pIssue.ID)

	open := func(u account.User, id uuid.UUID) error {
		_, r, err := e.attachments.Open(ctx, u, id)
		if err == nil {
			_, _ = io.Copy(io.Discard, r)
			_ = r.Close()
		}
		return err
	}
	err = open(outsider, secret.ID)
	var nf kit.NotFoundError
	if !errors.Is(err, kit.ErrNotFound) || !errors.As(err, &nf) || nf.Entity != "Attachment" {
		t.Errorf("outsider: Open = %v, want Attachment not found", err)
	}
	// The viewer in the context does not matter: Open reads for its actor.
	if _, _, err := e.attachments.Open(as(e.users.Member), outsider, secret.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("outsider with a member's context: Open = %v, want not found", err)
	}
	for name, u := range map[string]account.User{"member": e.users.Member, "admin": e.users.Admin, "owner": e.users.Owner} {
		if err := open(u, secret.ID); err != nil {
			t.Errorf("%s: Open = %v", name, err)
		}
	}

	// Pending uploads open for their uploader only, as before.
	mine := e.upload(t, outsider, "mine.txt", "mine", nil)
	if err := open(outsider, mine.ID); err != nil {
		t.Errorf("outsider: Open(own pending) = %v", err)
	}
	theirs := e.upload(t, e.users.Member, "theirs.txt", "theirs", nil)
	for name, u := range map[string]account.User{"outsider": outsider, "owner": e.users.Owner} {
		if err := open(u, theirs.ID); !errors.Is(err, kit.ErrNotFound) {
			t.Errorf("%s: Open(another's pending) = %v, want not found", name, err)
		}
	}

	// Lists of the hidden issue are empty.
	for name, ctx := range map[string]context.Context{"outsider": as(outsider), "no viewer": context.Background()} {
		got, err := e.attachments.List(ctx, pIssue.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("%s: List(P issue) = %v, want none", name, got)
		}
	}
	if got, err := e.attachments.List(as(e.users.Member), pIssue.ID); err != nil || len(got) != 1 {
		t.Errorf("member: List(P issue) = %v, %v", got, err)
	}
}
