package account_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/account"
)

// pendingMember adds a member who started a setup and did not confirm it.
func (e env) pendingMember(t *testing.T, owner account.User, email string) (account.User, string) {
	t.Helper()
	ctx := context.Background()
	inv, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	u, session, err := e.svc.AcceptInvite(ctx, inv.URL[strings.LastIndexByte(inv.URL, '/')+1:], "Max", email, "member-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartTwoFactorSetup(ctx, u.ID, "member-password"); err != nil {
		t.Fatal(err)
	}
	return u, session
}

// twoFactorLeft counts what a reset must remove for userID.
func (e env) twoFactorLeft(t *testing.T, userID uuid.UUID) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `
		SELECT (SELECT count(*) FROM users WHERE id = $1 AND
		          num_nonnulls(totp_secret, totp_enabled_at, totp_last_step, totp_pending_secret) > 0)
		     + (SELECT count(*) FROM recovery_codes WHERE user_id = $1)
		     + (SELECT count(*) FROM two_factor_challenges WHERE user_id = $1)
		     + (SELECT count(*) FROM sessions WHERE user_id = $1)`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestResetOneTwoFactor(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	e.enable(t, owner.ID, ownerPass, session)
	e.challenge(t, ownerEmail, ownerPass)
	member, _ := e.pendingMember(t, owner, "max@example.com")
	// A reset works without the key.
	e.svc.SetSecretKey(nil)
	m := e.withMailer()

	if err := e.svc.ResetTwoFactor(ctx, "nobody@example.com"); !errors.Is(err, account.ErrNoSuchUser) {
		t.Errorf("unknown email = %v", err)
	}
	if err := e.svc.ResetTwoFactor(ctx, strings.ToUpper(ownerEmail)); err != nil {
		t.Fatal(err)
	}
	if n := e.twoFactorLeft(t, owner.ID); n != 0 {
		t.Errorf("%d two-factor rows and sessions left", n)
	}
	if n := e.twoFactorLeft(t, member.ID); n == 0 {
		t.Error("another user was reset too")
	}
	if len(m.queued) != 1 || m.queued[0].Message.To != ownerEmail ||
		m.queued[0].Message.Subject != "Your two-factor authentication was reset" {
		t.Errorf("queued = %+v", m.queued)
	}
}

func TestResetWithoutTwoFactor(t *testing.T) {
	e, owner, _ := twoFactorEnv(t)
	m := e.withMailer()
	before := e.twoFactorLeft(t, owner.ID)
	if before == 0 {
		t.Fatal("no session to keep")
	}
	if err := e.svc.ResetTwoFactor(context.Background(), ownerEmail); !errors.Is(err, account.ErrTwoFactorOff) {
		t.Errorf("err = %v, want ErrTwoFactorOff", err)
	}
	if n := e.twoFactorLeft(t, owner.ID); n != before {
		t.Errorf("%d sessions, want %d", n, before)
	}
	if len(m.queued) != 0 {
		t.Errorf("queued = %+v", m.queued)
	}
}

func TestResetAllTwoFactor(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	e.enable(t, owner.ID, ownerPass, session)
	member, _ := e.pendingMember(t, owner, "max@example.com")
	e.svc.SetSecretKey(nil)
	m := e.withMailer()
	want := []string{ownerEmail, "max@example.com"}

	if got, err := e.svc.TwoFactorUsers(ctx); err != nil || !slices.Equal(got, want) {
		t.Fatalf("TwoFactorUsers = %v, %v", got, err)
	}

	// Without the email nothing changes.
	m.err = errors.New("outbox down")
	if got, err := e.svc.ResetAllTwoFactor(ctx); !errors.Is(err, m.err) || len(got) != 0 {
		t.Errorf("with a failing outbox = %v, %v", got, err)
	}
	if n := e.twoFactorLeft(t, owner.ID); n == 0 {
		t.Error("reset despite the failed email")
	}
	m.err = nil

	got, err := e.svc.ResetAllTwoFactor(ctx)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ResetAllTwoFactor = %v, %v", got, err)
	}
	for _, id := range []uuid.UUID{owner.ID, member.ID} {
		if n := e.twoFactorLeft(t, id); n != 0 {
			t.Errorf("%d two-factor rows and sessions left", n)
		}
	}
	if len(m.queued) != 2 {
		t.Errorf("queued %d emails, want 2", len(m.queued))
	}
	if got, err := e.svc.TwoFactorUsers(ctx); err != nil || len(got) != 0 {
		t.Errorf("TwoFactorUsers afterwards = %v, %v", got, err)
	}
}
