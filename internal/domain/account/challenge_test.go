package account_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/account"
)

// challenge does the password step of a user with two-factor authentication
// and returns the challenge token.
func (e env) challenge(t *testing.T, email, password string) string {
	t.Helper()
	u, session, err := e.svc.Login(context.Background(), email, password, ip)
	var cr *account.ChallengeRequired
	if !errors.As(err, &cr) || session != "" || u != (account.User{}) || cr.Token == "" {
		t.Fatalf("Login = %+v, %q, %v; want only a challenge", u, session, err)
	}
	return cr.Token
}

func (e env) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e env) verify(challenge, code string) (account.VerifyResult, error) {
	return e.svc.VerifyTwoFactor(context.Background(), challenge, code, ip)
}

func TestLoginWithTwoFactorGivesChallenge(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	e.enable(t, owner.ID, ownerPass, session)
	before := e.count(t, "sessions")

	token := e.challenge(t, ownerEmail, ownerPass)
	if n := e.count(t, "sessions"); n != before {
		t.Errorf("sessions %d -> %d, want no new one", before, n)
	}
	var stored int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM two_factor_challenges WHERE token_hash = $1`,
		[]byte(token)).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("token stored as is: %d, %v", stored, err)
	}
	if _, err := e.svc.UserBySession(ctx, token); !errors.Is(err, account.ErrUnauthenticated) {
		t.Errorf("challenge as session = %v, want ErrUnauthenticated", err)
	}

	member, _ := e.addMember(t, owner, account.RoleMember)
	if _, tok, err := e.svc.Login(ctx, member.Email, "member-password", ip); err != nil || tok == "" {
		t.Errorf("without 2FA = %q, %v; want a session", tok, err)
	}
}

func TestVerifyTwoFactor(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	token := e.challenge(t, ownerEmail, ownerPass)

	res, err := e.verify(token, e.code(secret))
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != owner.ID || res.RecoveryCodesLeft != nil {
		t.Errorf("result = %+v", res)
	}
	if u, err := e.svc.UserBySession(ctx, res.Session); err != nil || u.ID != owner.ID {
		t.Errorf("session: %+v, %v", u, err)
	}
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("reused challenge = %v, want ErrChallengeInvalid", err)
	}
	if _, err := e.verify("unknown", e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("unknown challenge = %v, want ErrChallengeInvalid", err)
	}
}

func TestChallengeExpires(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	token := e.challenge(t, ownerEmail, ownerPass)

	e.clock.add(5*time.Minute + time.Second)
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("expired = %v, want ErrChallengeInvalid", err)
	}
	// The next challenge removes the expired one.
	e.challenge(t, ownerEmail, ownerPass)
	if n := e.count(t, "two_factor_challenges"); n != 1 {
		t.Errorf("challenges = %d, want 1", n)
	}
}

func TestChallengeDiesAfterFiveFailures(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	token := e.challenge(t, ownerEmail, ownerPass)

	for i := range 5 {
		if _, err := e.verify(token, e.wrong(secret)); !isWrongCode(err) {
			t.Fatalf("attempt %d = %v, want wrong code", i+1, err)
		}
	}
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("6th = %v, want ErrChallengeInvalid", err)
	}
}

// Failures count against the user across challenges.
func TestVerifyTwoFactorFailuresLimited(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	for i := range 2 {
		token := e.challenge(t, ownerEmail, ownerPass)
		for j := range 5 {
			if _, err := e.verify(token, e.wrong(secret)); !isWrongCode(err) {
				t.Fatalf("challenge %d attempt %d = %v", i+1, j+1, err)
			}
		}
	}
	token := e.challenge(t, ownerEmail, ownerPass)
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrRateLimited) {
		t.Errorf("11th = %v, want ErrRateLimited", err)
	}
}

func TestRecoveryCodeSingleUse(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	_, codes := e.enable(t, owner.ID, ownerPass, session)
	typed := strings.ToLower(strings.ReplaceAll(codes[0], "-", ""))

	res, err := e.verify(e.challenge(t, ownerEmail, ownerPass), typed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Session == "" || res.RecoveryCodesLeft == nil || *res.RecoveryCodesLeft != 9 {
		t.Errorf("result = %+v", res)
	}
	if _, err := e.verify(e.challenge(t, ownerEmail, ownerPass), typed); !isWrongCode(err) {
		t.Errorf("code twice = %v, want wrong code", err)
	}
}

func TestVerifyTwoFactorReplayParallel(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	tokens := []string{e.challenge(t, ownerEmail, ownerPass), e.challenge(t, ownerEmail, ownerPass)}
	before := e.count(t, "sessions")
	code := e.code(secret)

	var wg sync.WaitGroup
	errs := make([]error, len(tokens))
	for i := range tokens {
		wg.Go(func() { _, errs[i] = e.verify(tokens[i], code) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !isWrongCode(err):
			t.Errorf("err = %v", err)
		}
	}
	if n := e.count(t, "sessions") - before; ok != 1 || n != 1 {
		t.Errorf("code accepted %d times, %d sessions; want 1", ok, n)
	}
}

func TestChallengeDiesOnPasswordChange(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	secret, _ := e.enable(t, owner.ID, ownerPass, session)

	token := e.challenge(t, ownerEmail, ownerPass)
	if err := e.svc.ChangePassword(ctx, owner.ID, ownerPass, "changed-password", session); err != nil {
		t.Fatal(err)
	}
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("after change = %v, want ErrChallengeInvalid", err)
	}

	token = e.challenge(t, ownerEmail, "changed-password")
	if err := e.svc.ResetPassword(ctx, ownerEmail, "operator-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("after reset = %v, want ErrChallengeInvalid", err)
	}
}

func TestDisabledBetweenSteps(t *testing.T) {
	e, owner, _ := twoFactorEnv(t)
	ctx := context.Background()
	member, memberSession := e.addMember(t, owner, account.RoleMember)
	secret, _ := e.enable(t, member.ID, "member-password", memberSession)
	token := e.challenge(t, member.Email, "member-password")

	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, "two_factor_challenges"); n != 0 {
		t.Errorf("challenges = %d, want 0", n)
	}
	// Enabling the user again does not bring the challenge back.
	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.verify(token, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("err = %v, want ErrChallengeInvalid", err)
	}
}

func TestResetPasswordWithTokenTwoFactor(t *testing.T) {
	e, owner, session, m := resetEnv(t)
	ctx := context.Background()
	e.svc.SetSecretKey(testKey(t, 1))
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	old := e.challenge(t, ownerEmail, ownerPass)
	e.requestReset(t, ownerEmail)
	link := m.lastToken(t)

	u, got, err := e.svc.ResetPasswordWithToken(ctx, link, "reset-password-1")
	var cr *account.ChallengeRequired
	if !errors.As(err, &cr) || got != "" || u != (account.User{}) {
		t.Fatalf("reset = %+v, %q, %v; want only a challenge", u, got, err)
	}
	if n := e.count(t, "sessions"); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
	if valid, err := e.svc.PasswordResetValid(ctx, link); err != nil || valid {
		t.Errorf("link still valid: %v, %v", valid, err)
	}
	if _, err := e.verify(old, e.code(secret)); !errors.Is(err, account.ErrChallengeInvalid) {
		t.Errorf("earlier challenge = %v, want ErrChallengeInvalid", err)
	}
	res, err := e.verify(cr.Token, e.code(secret))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := e.svc.UserBySession(ctx, res.Session); err != nil || s.ID != owner.ID {
		t.Errorf("session: %+v, %v", s, err)
	}
	e.challenge(t, ownerEmail, "reset-password-1")
}

// Cleaning up expired challenges must not wait for a row another transaction
// holds.
func TestChallengeCleanupSkipsLockedRows(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	e.enable(t, owner.ID, ownerPass, session)
	locked := e.challenge(t, ownerEmail, ownerPass)
	e.challenge(t, ownerEmail, ownerPass)
	e.clock.add(5*time.Minute + time.Second)

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM two_factor_challenges WHERE token_hash = $1 FOR UPDATE`,
		auth.HashSecret(locked)); err != nil {
		t.Fatal(err)
	}

	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _, err = e.svc.Login(short, ownerEmail, ownerPass, ip)
	var cr *account.ChallengeRequired
	if !errors.As(err, &cr) {
		t.Fatalf("Login = %v, want a challenge without waiting", err)
	}
	// The locked row stays, the other expired one is gone, the new one is there.
	var kept bool
	if err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM two_factor_challenges WHERE token_hash = $1)`,
		auth.HashSecret(locked)).Scan(&kept); err != nil || !kept {
		t.Errorf("locked row kept = %v, %v; want true", kept, err)
	}
	if n := e.count(t, "two_factor_challenges"); n != 2 {
		t.Errorf("challenges = %d, want 2", n)
	}
}
