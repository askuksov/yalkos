package account_test

import (
	"github.com/google/uuid"

	"context"
	"errors"
	"strings"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/account"
)

func TestRoleChangeRules(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	admin, _ := e.addMember(t, owner, account.RoleAdmin)
	member, _ := e.addMember(t, owner, account.RoleMember)

	if err := e.svc.UpdateMemberRole(ctx, owner, member.ID, account.RoleAdmin); err != nil {
		t.Errorf("owner promotes member: %v", err)
	}
	if err := e.svc.UpdateMemberRole(ctx, admin, member.ID, account.RoleMember); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("admin changes role: err = %v, want ErrForbidden", err)
	}
	if err := e.svc.UpdateMemberRole(ctx, owner, owner.ID, account.RoleAdmin); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("owner changes own role: err = %v, want ErrForbidden", err)
	}
	var ie *account.InputError
	if err := e.svc.UpdateMemberRole(ctx, owner, member.ID, account.RoleOwner); !errors.As(err, &ie) {
		t.Errorf("target role owner: err = %v, want InputError", err)
	}
	members, err := e.svc.ListMembers(ctx, member)
	if err != nil || len(members) != 3 {
		t.Errorf("ListMembers = %d, %v; want 3", len(members), err)
	}
}

func TestDisabledUserLosesSessionsAndKeys(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	member, session := e.addMember(t, owner, account.RoleMember)

	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UserBySession(ctx, session); !errors.Is(err, account.ErrUnauthenticated) {
		t.Errorf("session after disable: err = %v", err)
	}
	if _, _, err := e.svc.Login(ctx, member.Email, "member-password", ip); !errors.Is(err, account.ErrInvalidCredentials) {
		t.Errorf("login after disable: err = %v", err)
	}
	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Login(ctx, member.Email, "member-password", ip); err != nil {
		t.Errorf("login after enable: %v", err)
	}
}

func TestCannotDisableOwnerOrSelf(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	admin, _ := e.addMember(t, owner, account.RoleAdmin)
	member, _ := e.addMember(t, owner, account.RoleMember)

	if err := e.svc.SetMemberDisabled(ctx, admin, owner.ID, true); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("admin disables owner: err = %v", err)
	}
	if err := e.svc.SetMemberDisabled(ctx, admin, admin.ID, true); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("admin disables self: err = %v", err)
	}
	if err := e.svc.SetMemberDisabled(ctx, member, admin.ID, true); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("member disables admin: err = %v", err)
	}
}

func TestUserUpdatedAt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	member, _ := e.addMember(t, owner, account.RoleMember)
	before, err := e.svc.Member(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.UpdatedAt.IsZero() {
		t.Fatal("UpdatedAt is zero")
	}
	if err := e.svc.UpdateMemberRole(ctx, owner, member.ID, account.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	after, err := e.svc.Member(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("UpdatedAt %v, before %v", after.UpdatedAt, before.UpdatedAt)
	}
}

func TestWorkspaceRead(t *testing.T) {
	e := newEnv(t)
	e.setupOwner(t)
	ws, err := e.svc.Workspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ws.Name != "Acme" || ws.ID == uuid.Nil || ws.CreatedAt.IsZero() {
		t.Fatalf("workspace = %+v", ws)
	}
}

// Disabling a user cancels the notification emails still waiting for them;
// those to others and those already sent stay.
func TestDisableCancelsNotificationEmails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	member, _ := e.addMember(t, owner, account.RoleMember)
	other, _ := e.addMember(t, owner, account.RoleMember)
	add := func(to, status string) uuid.UUID {
		var id uuid.UUID
		if err := e.pool.QueryRow(ctx, `INSERT INTO email_messages (kind, recipient, subject, body_text, body_html, status, created_at)
			VALUES ('notification', $1, 'S', 'text', '<p>html</p>', $2, now()) RETURNING id`, to, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	pending, retrying := add(member.Email, "pending"), add(strings.ToUpper(member.Email), "retrying")
	sent, others := add(member.Email, "sent"), add(other.Email, "pending")
	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, true); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]string{pending: "canceled", retrying: "canceled", sent: "sent", others: "pending"} {
		var status string
		var body *string
		if err := e.pool.QueryRow(ctx, `SELECT status, body_text FROM email_messages WHERE id = $1`, id).Scan(&status, &body); err != nil {
			t.Fatal(err)
		}
		if status != want || (want == "canceled" && body != nil) {
			t.Errorf("email %s: status %q, body %v; want %q", id, status, body, want)
		}
	}
}
