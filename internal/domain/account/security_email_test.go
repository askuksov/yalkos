package account_test

import (
	"context"
	"encoding/base32"
	"errors"
	"strings"
	"testing"

	"github.com/askuksov/yalkos/internal/mail"
)

func TestSecurityEmailsQueued(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	m := e.withMailer()
	var secrets []string

	// next returns the one email queued since the last call.
	seen := 0
	next := func(subject string) string {
		t.Helper()
		if len(m.queued) != seen+1 {
			t.Fatalf("%q: %d new emails, want 1", subject, len(m.queued)-seen)
		}
		o := m.queued[seen]
		seen++
		if o.Kind != mail.KindSecurity || o.InviteID != nil || o.PasswordResetID != nil ||
			o.Message.To != ownerEmail || o.Message.Subject != subject {
			t.Errorf("%q: outgoing = %+v", subject, o)
		}
		if !strings.Contains(o.Message.Text, "http://yalkos.test/settings/security") {
			t.Errorf("%q: no settings link:\n%s", subject, o.Message.Text)
		}
		for _, s := range secrets {
			if strings.Contains(o.Message.Text, s) || strings.Contains(o.Message.HTML, s) {
				t.Errorf("%q: contains the secret value %q", subject, s)
			}
		}
		return o.Message.Text
	}
	keep := func(secret []byte, codes []string) {
		secrets = append(secrets, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret))
		for _, c := range codes {
			secrets = append(secrets, c, strings.ReplaceAll(c, "-", ""))
		}
	}

	old, codes := e.enable(t, owner.ID, ownerPass, session)
	keep(old, codes)
	next("Two-factor authentication is on")

	setup, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, e.code(old))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.queued) != seen {
		t.Fatalf("a pending authenticator queued an email")
	}
	secret := rawSecret(t, setup.Secret)
	codes, err = e.svc.ConfirmTwoFactorSetup(ctx, owner.ID, e.code(secret), session)
	if err != nil {
		t.Fatal(err)
	}
	keep(secret, codes)
	next("Your authenticator was replaced")

	codes, err = e.svc.RegenerateRecoveryCodes(ctx, owner.ID, e.code(secret))
	if err != nil {
		t.Fatal(err)
	}
	keep(secret, codes)
	next("New recovery codes were created")

	// A sign-in with the authenticator, or a wrong code, sends nothing.
	token := e.challenge(t, ownerEmail, ownerPass)
	if _, err := e.verify(token, e.wrong(secret)); !isWrongCode(err) {
		t.Fatalf("wrong code = %v", err)
	}
	if _, err := e.verify(token, e.code(secret)); err != nil {
		t.Fatal(err)
	}
	if len(m.queued) != seen {
		t.Fatalf("a sign-in with a code queued an email")
	}

	if _, err := e.verify(e.challenge(t, ownerEmail, ownerPass), codes[0]); err != nil {
		t.Fatal(err)
	}
	text := next("A recovery code was used to sign in")
	when := e.clock.now().UTC().Format("2006-01-02 15:04") + " UTC"
	if !strings.Contains(text, when) || !strings.Contains(text, ip) {
		t.Errorf("sign-in email lacks %q or %q:\n%s", when, ip, text)
	}

	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, e.code(secret)); err != nil {
		t.Fatal(err)
	}
	next("Two-factor authentication is off")
}

// The email is queued in the transaction of the change: when it cannot be,
// nothing changes.
func TestSecurityEmailFailureRollsBack(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	secret, codes := e.enable(t, owner.ID, ownerPass, session)
	token := e.challenge(t, ownerEmail, ownerPass)
	m := e.withMailer()
	m.err = errors.New("outbox down")

	if _, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, e.code(secret)); !errors.Is(err, m.err) {
		t.Errorf("regenerate = %v", err)
	}
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, e.code(secret)); !errors.Is(err, m.err) {
		t.Errorf("disable = %v", err)
	}
	if _, err := e.verify(token, codes[0]); !errors.Is(err, m.err) {
		t.Errorf("verify = %v", err)
	}
	if st := e.status(t, owner.ID); !st.Enabled || st.RecoveryCodesLeft != 10 {
		t.Errorf("status = %+v", st)
	}
	m.err = nil
	if _, err := e.verify(token, codes[0]); err != nil {
		t.Errorf("the same code and challenge afterwards: %v", err)
	}
}
