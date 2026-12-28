package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/app"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/store"
)

// resetTwoFactor runs "user reset-2fa". It works straight against the database
// and does not read the secret key, so it helps when the server cannot start.
func resetTwoFactor(args []string, env Env) int {
	fs := flag.NewFlagSet("user reset-2fa", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	email := fs.String("email", "", "email of the user")
	all := fs.Bool("all", false, "every user with two-factor authentication")
	yes := fs.Bool("yes", false, "do not ask before --all")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if (*email == "") == !*all {
		_, _ = fmt.Fprintf(env.Stderr, "user reset-2fa: give either --email or --all\n\n%s", usage)
		return 2
	}
	cfg, err := config.Load(env.Getenv)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return 1
	}
	ctx := ctxOf(env)
	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return 1
	}
	defer pool.Close()

	svc := account.New(pool, time.Now, cfg.BaseURL.String())
	if cfg.SMTP.Enabled() {
		logger := slog.New(slog.NewTextHandler(env.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
		mailer, err := app.NewInsertOnlyMailer(pool, cfg, logger)
		if err != nil {
			_, _ = fmt.Fprintln(env.Stderr, err)
			return 1
		}
		svc.SetMailer(mailer)
	}
	report := func(email string) {
		_, _ = fmt.Fprintf(env.Stdout, "two-factor authentication reset for %s\n", email)
	}

	if !*all {
		switch err := svc.ResetTwoFactor(ctx, *email); {
		case errors.Is(err, account.ErrNoSuchUser):
			_, _ = fmt.Fprintf(env.Stderr, "no user with email %s\n", *email)
			return 1
		case errors.Is(err, account.ErrTwoFactorOff):
			_, _ = fmt.Fprintf(env.Stdout, "%s has no two-factor authentication\n", *email)
			return 0
		case err != nil:
			_, _ = fmt.Fprintln(env.Stderr, err)
			return 1
		}
		report(*email)
		return 0
	}

	users, err := svc.TwoFactorUsers(ctx)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return 1
	}
	if len(users) == 0 {
		_, _ = fmt.Fprintln(env.Stdout, "no users have two-factor authentication")
		return 0
	}
	_, _ = fmt.Fprintln(env.Stdout, "will reset two-factor authentication for:")
	for _, u := range users {
		_, _ = fmt.Fprintln(env.Stdout, u)
	}
	if !*yes && !confirmed(env) {
		_, _ = fmt.Fprintln(env.Stderr, "aborted")
		return 1
	}
	done, err := svc.ResetAllTwoFactor(ctx)
	for _, u := range done {
		report(u)
	}
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return 1
	}
	return 0
}

// confirmed reads one line from stdin and accepts only "yes".
func confirmed(env Env) bool {
	_, _ = fmt.Fprint(env.Stderr, `type "yes" to continue: `)
	if env.Stdin == nil {
		return false
	}
	// A read error leaves what was read; anything but "yes" aborts.
	line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
	return strings.TrimSpace(line) == "yes"
}
