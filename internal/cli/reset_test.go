package cli

import (
	"context"
	"encoding/base32"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
)

// resetEnv is an instance whose owner and one member have two-factor
// authentication on. Its environment holds no secret key.
func resetEnv(t *testing.T) (vars map[string]string, env Env, pool *pgxpool.Pool) {
	t.Helper()
	url, pool := testdb.New(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	key, err := auth.ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(make([]byte, 32))))
	if err != nil {
		t.Fatal(err)
	}
	svc := account.New(pool, time.Now, "http://localhost:8080")
	svc.SetSecretKey(key)
	enable := func(id uuid.UUID, password, session string) {
		t.Helper()
		setup, err := svc.StartTwoFactorSetup(ctx, id, password)
		if err != nil {
			t.Fatal(err)
		}
		secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ConfirmTwoFactorSetup(ctx, id, auth.TOTPCode(secret, auth.TOTPStep(time.Now())), session); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RefreshSetupCode(ctx); err != nil {
		t.Fatal(err)
	}
	owner, session, err := svc.Setup(ctx, account.SetupInput{Code: svc.SetupCode(), WorkspaceName: "W", Name: "O",
		Email: "owner@example.com", Password: "owner-password"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	enable(owner.ID, "owner-password", session)
	inv, err := svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	member, session, err := svc.AcceptInvite(ctx, inv.URL[strings.LastIndexByte(inv.URL, '/')+1:], "M", "max@example.com", "member-password")
	if err != nil {
		t.Fatal(err)
	}
	enable(member.ID, "member-password", session)

	vars = map[string]string{"DATABASE_URL": url}
	return vars, Env{Ctx: ctx, Getenv: func(k string) string { return vars[k] }}, pool
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const enabledUsers = `SELECT count(*) FROM users WHERE totp_enabled_at IS NOT NULL`

func TestResetTwoFactorCommand(t *testing.T) {
	_, env, pool := resetEnv(t)

	code, out, errOut := run([]string{"user", "reset-2fa", "--email", "Owner@Example.com"}, env)
	if code != 0 || out != "two-factor authentication reset for Owner@Example.com\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if n := countRows(t, pool, enabledUsers); n != 1 {
		t.Errorf("%d users with two-factor authentication, want 1", n)
	}

	code, _, errOut = run([]string{"user", "reset-2fa", "--email", "nobody@example.com"}, env)
	if code != 1 || errOut != "no user with email nobody@example.com\n" {
		t.Errorf("unknown email: exit %d, stderr %q", code, errOut)
	}

	for _, args := range [][]string{
		{"user", "reset-2fa"},
		{"user", "reset-2fa", "--email", "max@example.com", "--all"},
	} {
		code, out, errOut = run(args, env)
		if code != 2 || out != "" || !strings.Contains(errOut, "Usage: yalkos <command>") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, want 2 + usage", args, code, out, errOut)
		}
	}
	if n := countRows(t, pool, enabledUsers); n != 1 {
		t.Errorf("%d users with two-factor authentication after bad calls, want 1", n)
	}
}

func TestResetAllTwoFactorConfirm(t *testing.T) {
	const list = "will reset two-factor authentication for:\nowner@example.com\nmax@example.com\n"
	const done = "two-factor authentication reset for owner@example.com\n" +
		"two-factor authentication reset for max@example.com\n"
	const prompt = `type "yes" to continue: `
	_, env, pool := resetEnv(t)

	for _, answer := range []string{"no\n", "y\n", ""} {
		env.Stdin = strings.NewReader(answer)
		code, out, errOut := run([]string{"user", "reset-2fa", "--all"}, env)
		if code != 1 || out != list || errOut != prompt+"aborted\n" {
			t.Errorf("answer %q: exit %d, stdout %q, stderr %q", answer, code, out, errOut)
		}
	}
	if n := countRows(t, pool, enabledUsers); n != 2 {
		t.Fatalf("%d users with two-factor authentication after aborting, want 2", n)
	}

	env.Stdin = strings.NewReader("yes\n")
	code, out, errOut := run([]string{"user", "reset-2fa", "--all"}, env)
	if code != 0 || out != list+done || errOut != prompt {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if n := countRows(t, pool, enabledUsers); n != 0 {
		t.Errorf("%d users with two-factor authentication, want 0", n)
	}

	code, out, errOut = run([]string{"user", "reset-2fa", "--all"}, env)
	if code != 0 || out != "no users have two-factor authentication\n" {
		t.Errorf("nobody left: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestResetAllTwoFactorYes(t *testing.T) {
	_, env, pool := resetEnv(t)
	code, out, errOut := run([]string{"user", "reset-2fa", "--all", "--yes"}, env)
	if code != 0 || errOut != "" || !strings.Contains(out, "two-factor authentication reset for max@example.com\n") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if n := countRows(t, pool, enabledUsers); n != 0 {
		t.Errorf("%d users with two-factor authentication, want 0", n)
	}
}

// A user without two-factor authentication keeps their sessions and gets no
// email.
func TestResetTwoFactorWithoutTwoFactor(t *testing.T) {
	vars, env, pool := resetEnv(t)
	if code, _, errOut := run([]string{"user", "reset-2fa", "--email", "max@example.com"}, env); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	const session = `INSERT INTO sessions (token_hash, user_id, expires_at)
		SELECT '\\x01'::bytea, id, now() + interval '1 day' FROM users WHERE email = 'max@example.com'`
	if _, err := pool.Exec(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	vars["SMTP_HOST"], vars["SMTP_FROM"] = "smtp.invalid", "yalkos@example.com"
	code, out, errOut := run([]string{"user", "reset-2fa", "--email", "max@example.com"}, env)
	if code != 0 || out != "max@example.com has no two-factor authentication\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE u.email = 'max@example.com'`); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM email_messages`); n != 0 {
		t.Errorf("%d emails, want 0", n)
	}
}

// The command is the way out when the server cannot start over its key: it
// does not read the key file.
func TestResetDoesNotNeedKey(t *testing.T) {
	vars, env, _ := resetEnv(t)
	for _, file := range []string{"", "/nonexistent/key"} {
		vars["SECRET_KEY_FILE"] = file
		code, _, errOut := run([]string{"user", "reset-2fa", "--email", "owner@example.com"}, env)
		if code != 0 {
			t.Errorf("SECRET_KEY_FILE=%q: exit %d, stderr %q", file, code, errOut)
		}
	}
}

// With SMTP set up, the command stores the email and its job for the server to
// send.
func TestResetTwoFactorQueuesEmail(t *testing.T) {
	vars, env, pool := resetEnv(t)
	vars["SMTP_HOST"], vars["SMTP_FROM"] = "smtp.invalid", "yalkos@example.com"
	code, _, errOut := run([]string{"user", "reset-2fa", "--email", "owner@example.com"}, env)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM email_messages
		WHERE recipient = 'owner@example.com' AND status = 'pending'`); n != 1 {
		t.Errorf("%d waiting emails, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM river_job
		WHERE kind = 'email_send' AND queue = 'email' AND state = 'available'`); n != 1 {
		t.Errorf("%d email jobs, want 1", n)
	}
}
