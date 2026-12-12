package account_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/mail"
)

var resetLink = regexp.MustCompile(`http://yalkos\.test/reset-password/([A-Za-z0-9_-]+)`)

// resetEnv is an instance with an owner, email on (fake mailer) and the
// background work of reset requests run inline.
func resetEnv(t *testing.T) (env, account.User, string, *fakeMailer) {
	t.Helper()
	e := newEnv(t)
	owner, session := e.setupOwner(t)
	m := e.withMailer()
	account.SetSyncBackground(e.svc)
	return e, owner, session, m
}

// resetToken is the token in the link of a queued reset email.
func resetToken(t *testing.T, o email.Outgoing) string {
	t.Helper()
	match := resetLink.FindStringSubmatch(o.Message.Text)
	if match == nil {
		t.Fatalf("reset email text has no reset link:\n%s", o.Message.Text)
	}
	return match[1]
}

// lastToken is the token of the newest queued reset email.
func (m *fakeMailer) lastToken(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.queued) == 0 {
		t.Fatal("no email queued")
	}
	return resetToken(t, m.queued[len(m.queued)-1])
}

func (m *fakeMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.queued)
}

func (e env) resetCount(t *testing.T, userID *uuid.UUID) int {
	t.Helper()
	var n int
	err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM password_resets WHERE $1::uuid IS NULL OR user_id = $1`, userID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e env) requestReset(t *testing.T, addr string) {
	t.Helper()
	if err := e.svc.RequestPasswordReset(context.Background(), addr, ip); err != nil {
		t.Fatalf("RequestPasswordReset(%q): %v", addr, err)
	}
}

func TestRequestResetSameAnswer(t *testing.T) {
	e, owner, _, m := resetEnv(t)
	ctx := context.Background()
	member, _ := e.addMember(t, owner, account.RoleMember)
	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, true); err != nil {
		t.Fatal(err)
	}

	for _, addr := range []string{ownerEmail, "nobody@example.com", member.Email} {
		if err := e.svc.RequestPasswordReset(ctx, addr, ip); err != nil {
			t.Errorf("RequestPasswordReset(%q) = %v, want nil", addr, err)
		}
	}
	if n := e.resetCount(t, nil); n != 1 {
		t.Errorf("%d password resets stored, want 1", n)
	}
	if n := e.resetCount(t, &owner.ID); n != 1 {
		t.Errorf("owner has %d password resets, want 1", n)
	}
	if len(m.queued) != 1 {
		t.Fatalf("queued %d emails, want 1", len(m.queued))
	}
	o := m.queued[0]
	if o.Kind != mail.KindPasswordReset || o.Message.To != ownerEmail || o.PasswordResetID == nil || o.InviteID != nil {
		t.Errorf("outgoing = %+v", o)
	}
	if !strings.Contains(o.Message.Text, "http://yalkos.test/reset-password/") {
		t.Errorf("text lacks the reset link:\n%s", o.Message.Text)
	}
	var id uuid.UUID
	if err := e.pool.QueryRow(ctx, `SELECT id FROM password_resets WHERE user_id = $1`, owner.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if *o.PasswordResetID != id {
		t.Errorf("email points to reset %s, want %s", *o.PasswordResetID, id)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, resetToken(t, o)); err != nil || !ok {
		t.Errorf("PasswordResetValid = %v, %v; want true", ok, err)
	}
}

func TestRequestResetEmailOff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setupOwner(t)
	account.SetSyncBackground(e.svc)
	if err := e.svc.RequestPasswordReset(ctx, ownerEmail, ip); !errors.Is(err, account.ErrEmailOff) {
		t.Errorf("no mailer: err = %v, want ErrEmailOff", err)
	}
	e.svc.SetMailer(&fakeMailer{})
	if err := e.svc.RequestPasswordReset(ctx, ownerEmail, ip); !errors.Is(err, account.ErrEmailOff) {
		t.Errorf("mailer off: err = %v, want ErrEmailOff", err)
	}
	if n := e.resetCount(t, nil); n != 0 {
		t.Errorf("%d password resets stored with email off", n)
	}
}

func TestRequestResetInvalidEmail(t *testing.T) {
	e, _, _, m := resetEnv(t)
	err := e.svc.RequestPasswordReset(context.Background(), "nope", ip)
	var ie *account.InputError
	if !errors.As(err, &ie) || ie.Field != "email" || ie.Reason != kit.ReasonInvalidFormat {
		t.Fatalf("err = %v, want InputError{email, invalid_format}", err)
	}
	if m.count() != 0 {
		t.Errorf("queued %d emails, want 0", m.count())
	}
}

func TestRequestResetLimits(t *testing.T) {
	e, _, _, m := resetEnv(t)
	ctx := context.Background()

	// Three per address per hour; more are answered the same way but send nothing.
	for i := range 4 {
		addr := ownerEmail
		if i == 3 {
			addr = strings.ToUpper(ownerEmail)
		}
		if err := e.svc.RequestPasswordReset(ctx, addr, ip); err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
	}
	if m.count() != 3 {
		t.Errorf("queued %d emails, want 3", m.count())
	}

	// Five per client address per 15 minutes, whatever the email.
	const other = "198.51.100.4"
	for i := range 5 {
		if err := e.svc.RequestPasswordReset(ctx, fmt.Sprintf("u%d@example.com", i), other); err != nil {
			t.Fatalf("request %d from one address: %v", i+1, err)
		}
	}
	if err := e.svc.RequestPasswordReset(ctx, "u9@example.com", other); !errors.Is(err, account.ErrRateLimited) {
		t.Errorf("6th request from one address: err = %v, want ErrRateLimited", err)
	}
}

// While every background slot is taken, a request is answered at once the
// same way and sends nothing.
func TestRequestResetDroppedWhenBusy(t *testing.T) {
	e, _, _, m := resetEnv(t)
	account.FillResetJobs(t, e.svc)
	done := make(chan error, 1)
	go func() { done <- e.svc.RequestPasswordReset(context.Background(), ownerEmail, ip) }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request blocked on a full background")
	}
	if m.count() != 0 || e.resetCount(t, nil) != 0 {
		t.Errorf("queued %d emails and stored %d resets, want none", m.count(), e.resetCount(t, nil))
	}
}

// A failed background job is logged through the service logger, without the
// address or the link.
func TestRequestResetLogsFailure(t *testing.T) {
	e, _, _, m := resetEnv(t)
	var buf bytes.Buffer
	e.svc.SetLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	m.err = errors.New("queue down")
	e.requestReset(t, ownerEmail)
	out := buf.String()
	if !strings.Contains(out, "password reset email not queued") || !strings.Contains(out, "queue down") {
		t.Fatalf("log = %s", out)
	}
	if strings.Contains(out, "example.com") || strings.Contains(out, "reset-password") {
		t.Errorf("log names the address or the link: %s", out)
	}
}

func TestRequestResetSupersedes(t *testing.T) {
	e, owner, _, m := resetEnv(t)
	ctx := context.Background()
	e.requestReset(t, ownerEmail)
	first := m.lastToken(t)
	e.requestReset(t, ownerEmail)
	second := m.lastToken(t)

	if n := e.resetCount(t, &owner.ID); n != 1 {
		t.Errorf("owner has %d password resets, want 1", n)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, first); err != nil || ok {
		t.Errorf("first link valid = %v, %v; want false", ok, err)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, second); err != nil || !ok {
		t.Errorf("second link valid = %v, %v; want true", ok, err)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, first, "brand-new-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("first link: err = %v, want ErrResetInvalid", err)
	}
}

func TestResetWithToken(t *testing.T) {
	e, owner, oldSession, m := resetEnv(t)
	ctx := context.Background()
	_, otherSession, err := e.svc.Login(ctx, ownerEmail, ownerPass, ip)
	if err != nil {
		t.Fatal(err)
	}
	_, apiKey, err := e.svc.CreateAPIKey(ctx, owner, "CI")
	if err != nil {
		t.Fatal(err)
	}
	e.requestReset(t, ownerEmail)
	token := m.lastToken(t)
	// A stray older link of the same user goes when the reset is used.
	_, strayHash := auth.NewToken()
	if _, err := e.pool.Exec(ctx, `INSERT INTO password_resets (user_id, token_hash, created_at, expires_at)
		VALUES ($1, $2, now(), now() + interval '1 hour')`, owner.ID, strayHash); err != nil {
		t.Fatal(err)
	}

	u, session, err := e.svc.ResetPasswordWithToken(ctx, token, "brand-new-password")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != owner.ID {
		t.Errorf("user = %+v, want the owner", u)
	}
	if got, err := e.svc.UserBySession(ctx, session); err != nil || got.ID != owner.ID {
		t.Errorf("returned session: %+v, %v", got, err)
	}
	for _, s := range []string{oldSession, otherSession} {
		if _, err := e.svc.UserBySession(ctx, s); !errors.Is(err, account.ErrUnauthenticated) {
			t.Errorf("earlier session still works: err = %v", err)
		}
	}
	if got, err := e.svc.UserByAPIKey(ctx, apiKey); err != nil || got.ID != owner.ID {
		t.Errorf("API key after reset: %+v, %v", got, err)
	}
	if _, _, err := e.svc.Login(ctx, ownerEmail, ownerPass, ip); !errors.Is(err, account.ErrInvalidCredentials) {
		t.Errorf("old password: err = %v, want ErrInvalidCredentials", err)
	}
	if _, _, err := e.svc.Login(ctx, ownerEmail, "brand-new-password", ip); err != nil {
		t.Errorf("new password: %v", err)
	}
	// The used reset stays marked as used (so its waiting email is dropped);
	// every other reset of the user is gone.
	var used int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM password_resets WHERE user_id = $1 AND used_at IS NOT NULL`, owner.ID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if n := e.resetCount(t, &owner.ID); n != 1 || used != 1 {
		t.Errorf("owner has %d resets (%d used), want 1 used", n, used)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, token, "another-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("second use: err = %v, want ErrResetInvalid", err)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, token); err != nil || ok {
		t.Errorf("used link valid = %v, %v; want false", ok, err)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, "not-a-token", "another-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("unknown token: err = %v, want ErrResetInvalid", err)
	}
}

func TestResetExpired(t *testing.T) {
	e, _, _, m := resetEnv(t)
	ctx := context.Background()
	e.requestReset(t, ownerEmail)
	token := m.lastToken(t)
	e.clock.add(61 * time.Minute)
	if ok, err := e.svc.PasswordResetValid(ctx, token); err != nil || ok {
		t.Errorf("expired link valid = %v, %v; want false", ok, err)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, token, "brand-new-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("err = %v, want ErrResetInvalid", err)
	}
}

func TestResetDisabledUser(t *testing.T) {
	e, owner, _, m := resetEnv(t)
	ctx := context.Background()
	member, _ := e.addMember(t, owner, account.RoleMember)
	e.requestReset(t, member.Email)
	token := m.lastToken(t)
	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, token); err != nil || ok {
		t.Errorf("link of a disabled user valid = %v, %v; want false", ok, err)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, token, "brand-new-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("err = %v, want ErrResetInvalid", err)
	}
}

// Disabling a user deletes their reset links, and their waiting reset emails
// go with them; enabling the user again does not bring an old link back.
func TestDisableDeletesResets(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	member, _ := e.addMember(t, owner, account.RoleMember)
	e.withEmailService(t)
	account.SetSyncBackground(e.svc)
	e.requestReset(t, member.Email)
	var text string
	if err := e.pool.QueryRow(ctx, `SELECT body_text FROM email_messages WHERE kind = 'password_reset'`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	token := resetToken(t, email.Outgoing{Message: mail.Message{Text: text}})

	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.resetCount(t, &member.ID); n != 0 {
		t.Errorf("disabled user has %d password resets, want 0", n)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM email_messages`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d email messages left after disabling, want 0", n)
	}

	if err := e.svc.SetMemberDisabled(ctx, owner, member.ID, false); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, token); err != nil || ok {
		t.Errorf("old link valid after re-enabling = %v, %v; want false", ok, err)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, token, "brand-new-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("err = %v, want ErrResetInvalid", err)
	}
}

func TestResetShortPassword(t *testing.T) {
	e, _, _, m := resetEnv(t)
	ctx := context.Background()
	e.requestReset(t, ownerEmail)
	token := m.lastToken(t)
	_, _, err := e.svc.ResetPasswordWithToken(ctx, token, "short")
	var ie *account.InputError
	if !errors.As(err, &ie) || ie.Field != "password" || ie.Reason != kit.ReasonTooShort {
		t.Fatalf("err = %v, want InputError{password, too_short}", err)
	}
	if ok, err := e.svc.PasswordResetValid(ctx, token); err != nil || !ok {
		t.Errorf("link valid after a rejected password = %v, %v; want true", ok, err)
	}
}

func TestChangePasswordClearsResets(t *testing.T) {
	e, owner, session, m := resetEnv(t)
	ctx := context.Background()
	e.requestReset(t, ownerEmail)
	token := m.lastToken(t)
	if err := e.svc.ChangePassword(ctx, owner.ID, ownerPass, "brand-new-password", session); err != nil {
		t.Fatal(err)
	}
	if n := e.resetCount(t, &owner.ID); n != 0 {
		t.Errorf("owner has %d password resets after a password change, want 0", n)
	}
	if _, _, err := e.svc.ResetPasswordWithToken(ctx, token, "another-password"); !errors.Is(err, account.ErrResetInvalid) {
		t.Errorf("err = %v, want ErrResetInvalid", err)
	}
}

func TestCLIResetClearsResets(t *testing.T) {
	e, owner, _, _ := resetEnv(t)
	e.requestReset(t, ownerEmail)
	if err := e.svc.ResetPassword(context.Background(), ownerEmail, "brand-new-password"); err != nil {
		t.Fatal(err)
	}
	if n := e.resetCount(t, &owner.ID); n != 0 {
		t.Errorf("owner has %d password resets after a CLI reset, want 0", n)
	}
}

// With the real outbox, the email row points to the reset, and a newer
// request removes the earlier email with its reset.
func TestResetEmailStored(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	e.withEmailService(t)
	account.SetSyncBackground(e.svc)
	e.requestReset(t, ownerEmail)
	e.requestReset(t, ownerEmail)

	var n int
	var kind, recipient string
	err := e.pool.QueryRow(ctx, `SELECT count(*) OVER (), m.kind, m.recipient FROM email_messages m
		JOIN password_resets r ON r.id = m.password_reset_id WHERE r.user_id = $1`, owner.ID).Scan(&n, &kind, &recipient)
	if err != nil {
		t.Fatal(err)
	}
	var total int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM email_messages`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if n != 1 || total != 1 || kind != string(mail.KindPasswordReset) || recipient != ownerEmail {
		t.Errorf("emails: %d linked, %d in total, kind %q to %q; want one password_reset to %s", n, total, kind, recipient, ownerEmail)
	}
}
