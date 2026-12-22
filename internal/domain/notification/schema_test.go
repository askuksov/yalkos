package notification_test

import (
	"context"
	"testing"

	"github.com/askuksov/yalkos/internal/testfx"
)

func TestEmailMessageKinds(t *testing.T) {
	ctx := context.Background()
	pool, _, _ := testfx.New(t)
	insert := func(kind string, withInvite bool) error {
		_, err := pool.Exec(ctx, `INSERT INTO email_messages (kind, recipient, subject, status, created_at, invite_id)
			VALUES ($1, 'a@example.com', 's', 'pending', now(), CASE WHEN $2 THEN (SELECT id FROM invites LIMIT 1) END)`, kind, withInvite)
		return err
	}
	if err := insert("notification", false); err != nil {
		t.Errorf("a notification email with no reference is refused: %v", err)
	}
	if err := insert("notification", true); err == nil {
		t.Error("a notification email that points to an invite is accepted")
	}
	if err := insert("invite", false); err == nil {
		t.Error("an invite email with no invite is accepted")
	}
}
