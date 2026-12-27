package account_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
)

func testKey(t *testing.T, fill byte) *auth.SecretKey {
	t.Helper()
	k, err := auth.ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// twoFactorEnv is an instance with an owner and a secret key.
func twoFactorEnv(t *testing.T) (env, account.User, string) {
	t.Helper()
	e := newEnv(t)
	owner, session := e.setupOwner(t)
	e.svc.SetSecretKey(testKey(t, 1))
	return e, owner, session
}

func rawSecret(t *testing.T, b32 string) []byte {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil {
		t.Fatalf("secret %q: %v", b32, err)
	}
	return raw
}

// code is a fresh TOTP code: the clock moves one step, so it was never used.
func (e env) code(secret []byte) string {
	e.clock.add(30 * time.Second)
	return auth.TOTPCode(secret, auth.TOTPStep(e.clock.now()))
}

// wrong is a six-digit code that secret does not accept now.
func (e env) wrong(secret []byte) string {
	step := auth.TOTPStep(e.clock.now())
	valid := []string{}
	for s := step - 1; s <= step+2; s++ {
		valid = append(valid, auth.TOTPCode(secret, s))
	}
	for _, c := range []string{"000000", "111111", "222222", "333333", "444444"} {
		if !slices.Contains(valid, c) {
			return c
		}
	}
	return "555555"
}

// enable turns 2FA on for userID and returns the secret and the recovery codes.
func (e env) enable(t *testing.T, userID uuid.UUID, password, session string) ([]byte, []string) {
	t.Helper()
	ctx := context.Background()
	setup, err := e.svc.StartTwoFactorSetup(ctx, userID, password)
	if err != nil {
		t.Fatalf("StartTwoFactorSetup: %v", err)
	}
	secret := rawSecret(t, setup.Secret)
	codes, err := e.svc.ConfirmTwoFactorSetup(ctx, userID, e.code(secret), session)
	if err != nil {
		t.Fatalf("ConfirmTwoFactorSetup: %v", err)
	}
	return secret, codes
}

func (e env) status(t *testing.T, userID uuid.UUID) account.TwoFactorStatus {
	t.Helper()
	st, err := e.svc.TwoFactorStatus(context.Background(), userID)
	if err != nil {
		t.Fatalf("TwoFactorStatus: %v", err)
	}
	return st
}

func (e env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func isWrongCode(err error) bool {
	var ie *account.InputError
	return errors.As(err, &ie) && ie.Field == "code" && ie.Reason == kit.ReasonMismatch
}

func TestSetupFlow(t *testing.T) {
	e, owner, keep := twoFactorEnv(t)
	ctx := context.Background()
	_, other, err := e.svc.Login(ctx, ownerEmail, ownerPass, ip)
	if err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, owner.ID); !st.Available || st.Enabled || st.Required || st.SetupRequired || st.RecoveryCodesLeft != 0 {
		t.Errorf("status before = %+v", st)
	}
	e.exec(t, `INSERT INTO two_factor_challenges (token_hash, user_id, created_at, expires_at)
		VALUES ('x', $1, now(), now() + interval '5 minutes')`, owner.ID)

	if _, err := e.svc.ConfirmTwoFactorSetup(ctx, owner.ID, "123456", keep); !errors.Is(err, account.ErrTwoFactorOff) {
		t.Errorf("confirm without setup = %v, want ErrTwoFactorOff", err)
	}
	setup, err := e.svc.StartTwoFactorSetup(ctx, owner.ID, ownerPass)
	if err != nil {
		t.Fatal(err)
	}
	secret := rawSecret(t, setup.Secret)
	if want := auth.TOTPURI("Yalkos", ownerEmail, setup.Secret); setup.URI != want {
		t.Errorf("URI = %q, want %q", setup.URI, want)
	}
	if _, err := e.svc.ConfirmTwoFactorSetup(ctx, owner.ID, e.wrong(secret), keep); !isWrongCode(err) {
		t.Errorf("wrong code = %v", err)
	}
	codes, err := e.svc.ConfirmTwoFactorSetup(ctx, owner.ID, e.code(secret), keep)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 10 {
		t.Errorf("%d recovery codes, want 10", len(codes))
	}
	if st := e.status(t, owner.ID); !st.Enabled || st.RecoveryCodesLeft != 10 {
		t.Errorf("status after = %+v", st)
	}
	u, err := e.svc.UserBySession(ctx, keep)
	if err != nil || !u.TwoFactorEnabled || u.TwoFactorGated {
		t.Errorf("kept session: %+v, %v", u, err)
	}
	if _, err := e.svc.UserBySession(ctx, other); !errors.Is(err, account.ErrUnauthenticated) {
		t.Errorf("other session = %v, want ErrUnauthenticated", err)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM two_factor_challenges`).Scan(&n); err != nil || n != 0 {
		t.Errorf("challenges left = %d, %v", n, err)
	}
}

func TestStartRefusedWhenEnabled(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	e.enable(t, owner.ID, ownerPass, session)
	_, err := e.svc.StartTwoFactorSetup(context.Background(), owner.ID, ownerPass)
	if !errors.Is(err, account.ErrTwoFactorEnabled) {
		t.Fatalf("err = %v, want ErrTwoFactorEnabled", err)
	}
}

func TestStartWithoutKey(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setupOwner(t)
	_, err := e.svc.StartTwoFactorSetup(context.Background(), owner.ID, ownerPass)
	if !errors.Is(err, account.ErrTwoFactorUnavailable) {
		t.Fatalf("err = %v, want ErrTwoFactorUnavailable", err)
	}
	if st := e.status(t, owner.ID); st.Available {
		t.Errorf("status = %+v, want unavailable", st)
	}
}

func TestSetupWrongPassword(t *testing.T) {
	e, owner, _ := twoFactorEnv(t)
	_, err := e.svc.StartTwoFactorSetup(context.Background(), owner.ID, "wrong-password")
	if !errors.Is(err, account.ErrInvalidCredentials) {
		t.Fatalf("err = %v, want ErrInvalidCredentials", err)
	}
}

func TestReplaceAuthenticator(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, "123456"); !errors.Is(err, account.ErrTwoFactorOff) {
		t.Errorf("replace while off = %v, want ErrTwoFactorOff", err)
	}
	old, oldCodes := e.enable(t, owner.ID, ownerPass, session)

	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, e.code(old)); err != nil {
		t.Fatalf("ReplaceAuthenticator: %v", err)
	}
	// The old authenticator still works until the new one is confirmed.
	setup, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, e.code(old))
	if err != nil {
		t.Fatalf("old code before confirm: %v", err)
	}
	next := rawSecret(t, setup.Secret)

	var before, after time.Time
	const enabledAt = `SELECT totp_enabled_at FROM users WHERE id = $1`
	if err := e.pool.QueryRow(ctx, enabledAt, owner.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	newCodes, err := e.svc.ConfirmTwoFactorSetup(ctx, owner.ID, e.code(next), session)
	if err != nil {
		t.Fatalf("confirm new: %v", err)
	}
	if err := e.pool.QueryRow(ctx, enabledAt, owner.ID).Scan(&after); err != nil || !after.Equal(before) {
		t.Errorf("enabled at %v -> %v, %v; want kept", before, after, err)
	}
	if _, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, e.code(old)); !isWrongCode(err) {
		t.Errorf("old secret after confirm = %v, want wrong code", err)
	}
	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, oldCodes[0]); !isWrongCode(err) {
		t.Errorf("old recovery code = %v, want wrong code", err)
	}
	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, e.code(next)); err != nil {
		t.Errorf("new secret: %v", err)
	}

	// A recovery code works instead of TOTP, once; typed loosely.
	typed := " " + strings.ToLower(newCodes[0])
	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, typed); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if st := e.status(t, owner.ID); st.RecoveryCodesLeft != 9 {
		t.Errorf("codes left = %d, want 9", st.RecoveryCodesLeft)
	}
	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, newCodes[0]); !isWrongCode(err) {
		t.Errorf("recovery code twice = %v, want wrong code", err)
	}
}

func TestRegenerateRecoveryCodes(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	if _, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, "123456"); !errors.Is(err, account.ErrTwoFactorOff) {
		t.Errorf("regenerate while off = %v, want ErrTwoFactorOff", err)
	}
	secret, old := e.enable(t, owner.ID, ownerPass, session)
	if _, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, old[0]); !isWrongCode(err) {
		t.Errorf("regenerate with a recovery code = %v, want wrong code", err)
	}
	codes, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, e.code(secret))
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 10 || e.status(t, owner.ID).RecoveryCodesLeft != 10 {
		t.Errorf("%d codes, status %+v", len(codes), e.status(t, owner.ID))
	}
	if _, err := e.svc.ReplaceAuthenticator(ctx, owner.ID, ownerPass, old[1]); !isWrongCode(err) {
		t.Errorf("old recovery code = %v, want wrong code", err)
	}
}

// Parallel requests with the same code: exactly one is accepted.
func TestCodeAcceptedOnce(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	secret, _ := e.enable(t, owner.ID, ownerPass, session)
	code := e.code(secret)

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { _, errs[i] = e.svc.RegenerateRecoveryCodes(context.Background(), owner.ID, code) })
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
	if ok != 1 {
		t.Errorf("code accepted %d times, want 1", ok)
	}
}

func TestDisable(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	secret, codes := e.enable(t, owner.ID, ownerPass, session)

	if err := e.svc.DisableTwoFactor(ctx, owner.ID, "wrong-password", e.code(secret)); !errors.Is(err, account.ErrInvalidCredentials) {
		t.Errorf("wrong password = %v", err)
	}
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, e.wrong(secret)); !isWrongCode(err) {
		t.Errorf("wrong code = %v", err)
	}
	if err := e.svc.SetTwoFactorRequired(ctx, owner, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, e.code(secret)); !errors.Is(err, account.ErrTwoFactorEnforced) {
		t.Errorf("while required = %v, want ErrTwoFactorEnforced", err)
	}
	if err := e.svc.SetTwoFactorRequired(ctx, owner, false); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, codes[0]); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if st := e.status(t, owner.ID); st.Enabled || st.RecoveryCodesLeft != 0 {
		t.Errorf("status = %+v", st)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM recovery_codes) +
		(SELECT count(*) FROM users WHERE totp_secret IS NOT NULL OR totp_enabled_at IS NOT NULL
			OR totp_last_step IS NOT NULL OR totp_pending_secret IS NOT NULL)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("leftovers = %d, %v", n, err)
	}
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, "123456"); !errors.Is(err, account.ErrTwoFactorOff) {
		t.Errorf("disable while off = %v, want ErrTwoFactorOff", err)
	}
}

func TestSetRequired(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	admin, _ := e.addMember(t, owner, account.RoleAdmin)
	member, memberSession := e.addMember(t, owner, account.RoleMember)

	if err := e.svc.SetTwoFactorRequired(ctx, admin, true); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("admin = %v, want ErrForbidden", err)
	}
	if err := e.svc.SetTwoFactorRequired(ctx, owner, true); !errors.Is(err, account.ErrOwnerNeedsTwoFactor) {
		t.Errorf("owner without 2FA = %v, want ErrOwnerNeedsTwoFactor", err)
	}
	e.enable(t, owner.ID, ownerPass, session)
	e.svc.SetSecretKey(nil)
	if err := e.svc.SetTwoFactorRequired(ctx, owner, true); !errors.Is(err, account.ErrTwoFactorUnavailable) {
		t.Errorf("without key = %v, want ErrTwoFactorUnavailable", err)
	}
	e.svc.SetSecretKey(testKey(t, 1))

	u, err := e.svc.UserBySession(ctx, memberSession)
	if err != nil || u.TwoFactorGated {
		t.Fatalf("before: %+v, %v", u, err)
	}
	if err := e.svc.SetTwoFactorRequired(ctx, owner, true); err != nil {
		t.Fatal(err)
	}
	u, err = e.svc.UserBySession(ctx, memberSession)
	if err != nil || !u.TwoFactorGated || u.TwoFactorEnabled {
		t.Fatalf("required: %+v, %v", u, err)
	}
	if st := e.status(t, member.ID); !st.Required || !st.SetupRequired {
		t.Errorf("status = %+v", st)
	}
	e.enable(t, member.ID, "member-password", memberSession)
	u, err = e.svc.UserBySession(ctx, memberSession)
	if err != nil || u.TwoFactorGated || !u.TwoFactorEnabled {
		t.Errorf("after setup: %+v, %v", u, err)
	}
}

func TestCodeFailuresLimited(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	secret, _ := e.enable(t, owner.ID, ownerPass, session)

	// Password and code failures share the limit.
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, "wrong-password", "123456"); !errors.Is(err, account.ErrInvalidCredentials) {
		t.Fatalf("wrong password = %v", err)
	}
	for i := range 9 {
		if _, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, e.wrong(secret)); !isWrongCode(err) {
			t.Fatalf("attempt %d = %v", i+2, err)
		}
	}
	if _, err := e.svc.RegenerateRecoveryCodes(ctx, owner.ID, e.code(secret)); !errors.Is(err, account.ErrRateLimited) {
		t.Errorf("11th = %v, want ErrRateLimited", err)
	}
	if err := e.svc.DisableTwoFactor(ctx, owner.ID, ownerPass, e.code(secret)); !errors.Is(err, account.ErrRateLimited) {
		t.Errorf("disable after the limit = %v, want ErrRateLimited", err)
	}
}

func TestCheckTwoFactorKey(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	check := func(name string, key *auth.SecretKey, want error) {
		t.Helper()
		e.svc.SetSecretKey(key)
		if err := e.svc.CheckTwoFactorKey(ctx); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", name, err, want)
		}
	}
	check("nothing enabled, no key", nil, nil)
	e.svc.SetSecretKey(testKey(t, 1))
	if _, err := e.svc.StartTwoFactorSetup(ctx, owner.ID, ownerPass); err != nil {
		t.Fatal(err)
	}
	check("only pending, no key", nil, nil)
	check("only pending, other key", testKey(t, 2), nil)
	e.exec(t, `UPDATE workspaces SET require_two_factor = true`)
	check("required, no key", nil, account.ErrKeyMissing)
	e.exec(t, `UPDATE workspaces SET require_two_factor = false`)

	e.svc.SetSecretKey(testKey(t, 1))
	e.enable(t, owner.ID, ownerPass, session)
	check("enabled, same key", testKey(t, 1), nil)
	check("enabled, no key", nil, account.ErrKeyMissing)
	check("enabled, other key", testKey(t, 2), account.ErrKeyMismatch)
}

func TestSecretSealedAtRest(t *testing.T) {
	e, owner, session := twoFactorEnv(t)
	ctx := context.Background()
	secret, codes := e.enable(t, owner.ID, ownerPass, session)

	var stored []byte
	if err := e.pool.QueryRow(ctx, `SELECT totp_secret FROM users WHERE id = $1`, owner.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	b32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	if len(stored) == 0 || stored[0] != 0x01 || bytes.Contains(stored, secret) || bytes.Contains(stored, []byte(b32)) {
		t.Errorf("stored secret %x is not sealed", stored)
	}
	for _, c := range codes {
		normalized, _ := auth.NormalizeRecoveryCode(c)
		for _, plain := range []string{c, normalized} {
			sum := sha256.Sum256([]byte(plain))
			var n int
			if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM recovery_codes WHERE code_hash = $1 OR code_hash = $2`,
				sum[:], []byte(plain)).Scan(&n); err != nil || n != 0 {
				t.Errorf("code %q stored without the key: %d, %v", plain, n, err)
			}
		}
	}
}
