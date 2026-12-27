// Package account implements workspace setup, users, sessions, invites and API keys.
package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/ratelimit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Role is a workspace role.
type Role string

// Roles.
const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// User is a workspace member as seen by the rest of the app (no password hash).
type User struct {
	ID        uuid.UUID
	Email     string
	Name      string
	Role      Role
	Disabled  bool
	CreatedAt time.Time
	UpdatedAt time.Time

	// TwoFactorEnabled: the user signs in with an authenticator code.
	TwoFactorEnabled bool
	// TwoFactorGated: the workspace requires two-factor authentication and
	// the user has not turned it on. Set by UserBySession only.
	TwoFactorGated bool
}

// IsAdmin reports Owner or Admin.
func (u User) IsAdmin() bool { return u.Role == RoleOwner || u.Role == RoleAdmin }

const sessionTTL = 30 * 24 * time.Hour

// Service holds account business rules.
type Service struct {
	pool    *pgxpool.Pool
	q       *q.Queries
	now     func() time.Time
	baseURL string

	mu        sync.Mutex
	setupCode string
	mailer    Mailer

	// afterPasswordCheck runs after Login or ChangePassword accept a
	// password (tests only; nil in production).
	afterPasswordCheck func()

	// Login: 10 failures per (email, client network) per 15 min, and 100 per email per hour.
	loginPair  *ratelimit.Attempts
	loginEmail *ratelimit.Attempts
	// Setup code: 10 failures per client network per 15 min, 100 in total per hour.
	setupFails  *ratelimit.Attempts
	setupGlobal *ratelimit.Attempts
	// Current-password check in ChangePassword: 10 failures per user per 15 min.
	passwordFails *ratelimit.Attempts
	// Password reset requests (every request counts): 5 per client network
	// per 15 min, 3 per email address per hour.
	resetIP    *ratelimit.Attempts
	resetEmail *ratelimit.Attempts
	// Password and code checks of two-factor authentication: 10 failures per
	// user per 15 min.
	codeFails *ratelimit.Attempts

	// background runs work that outlives the request; bg tracks it.
	// resetJobs bounds the reset requests in the background at once.
	background func(func())
	bg         sync.WaitGroup
	resetJobs  chan struct{}
	logger     *slog.Logger

	// Set once at wiring, see SetSecretKey, SetDemotionHook and SetAccessNotifier.
	secretKey      *auth.SecretKey
	demoted        DemotionHook
	accessNotifier func(ctx context.Context, tx *q.Queries) error
}

// New builds the service; now is the clock (time.Now in production),
// baseURL is the public URL used in invite links.
func New(pool *pgxpool.Pool, now func() time.Time, baseURL string) *Service {
	s := &Service{
		pool:          pool,
		q:             q.New(pool),
		now:           now,
		baseURL:       strings.TrimRight(baseURL, "/"),
		loginPair:     ratelimit.NewAttempts(10, 15*time.Minute, time.Now),
		loginEmail:    ratelimit.NewAttempts(100, time.Hour, time.Now),
		setupFails:    ratelimit.NewAttempts(10, 15*time.Minute, time.Now),
		setupGlobal:   ratelimit.NewAttempts(100, time.Hour, time.Now),
		passwordFails: ratelimit.NewAttempts(10, 15*time.Minute, time.Now),
		resetIP:       ratelimit.NewAttempts(5, 15*time.Minute, time.Now),
		resetEmail:    ratelimit.NewAttempts(3, time.Hour, time.Now),
		codeFails:     ratelimit.NewAttempts(10, 15*time.Minute, time.Now),
		resetJobs:     make(chan struct{}, maxResetJobs),
		logger:        slog.Default(),
	}
	s.background = func(f func()) { s.bg.Go(f) }
	return s
}

// WaitBackground waits for the background work started so far (password
// reset requests), so it ends before the database pool closes.
func (s *Service) WaitBackground() { s.bg.Wait() }

// SetLogger sets the logger of background work (slog.Default until set).
func (s *Service) SetLogger(l *slog.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logger = l
}

func (s *Service) log() *slog.Logger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logger
}

// Mailer is the part of email.Service account uses; nil = email off.
type Mailer interface {
	Enabled() bool
	Queue(ctx context.Context, tx pgx.Tx, db *q.Queries, o email.Outgoing) (bool, error)
}

// SetMailer sets the outgoing email service; without one, invites are not
// emailed.
func (s *Service) SetMailer(m Mailer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mailer = m
}

// mailerOn returns the mailer when email can be sent, else nil.
func (s *Service) mailerOn() Mailer {
	s.mu.Lock()
	m := s.mailer
	s.mu.Unlock()
	if m == nil || !m.Enabled() {
		return nil
	}
	return m
}

// EmailEnabled reports whether email can be sent (invites, password resets).
func (s *Service) EmailEnabled() bool { return s.mailerOn() != nil }

func toUser(u q.User) User {
	return User{
		ID: u.ID, Email: u.Email, Name: u.Name, Role: Role(u.Role), Disabled: u.Disabled,
		CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt, TwoFactorEnabled: u.TotpEnabledAt != nil,
	}
}

// Workspace is the instance's one workspace.
type Workspace struct {
	ID        uuid.UUID
	Name      string
	CreatedAt time.Time
}

// Workspace reads the workspace.
func (s *Service) Workspace(ctx context.Context) (Workspace, error) {
	w, err := s.q.GetWorkspace(ctx)
	if err != nil {
		return Workspace{}, fmt.Errorf("get workspace: %w", err)
	}
	return Workspace{ID: w.ID, Name: w.Name, CreatedAt: w.CreatedAt}, nil
}

// inTx runs fn in a transaction.
func (s *Service) inTx(ctx context.Context, fn func(*q.Queries) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(s.q.WithTx(tx)) })
}

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && (constraint == "" || pgErr.ConstraintName == constraint)
}

func validateEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 254 || !strings.Contains(email, "@") {
		return "", kit.Input("email", kit.ReasonInvalidFormat, "enter a valid email address")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return "", kit.Input("email", kit.ReasonInvalidFormat, "enter a valid email address")
	}
	return email, nil
}

// bareAddress validates one email address and returns it without a display
// name: "Bob <bob@example.com>" gives "bob@example.com". A list of addresses
// is refused.
func bareAddress(s string) (string, error) {
	v, err := validateEmail(s)
	if err != nil {
		return "", err
	}
	a, err := mail.ParseAddress(v)
	if err != nil {
		return "", kit.Input("email", kit.ReasonInvalidFormat, "enter a valid email address")
	}
	// A quoted local part such as "a b" loses its quotes in the bare form,
	// which then cannot be sent to.
	if _, err := mail.ParseAddress(a.Address); err != nil {
		return "", kit.Input("email", kit.ReasonInvalidFormat, "enter a valid email address")
	}
	return a.Address, nil
}

func validateText(field, v string) (string, error) {
	v = strings.TrimSpace(v)
	switch n := utf8.RuneCountInString(v); {
	case n < 1:
		return "", kit.Input(field, kit.ReasonRequired, "must be 1–100 characters")
	case n > 100:
		return "", kit.Input(field, kit.ReasonTooLong, "must be 1–100 characters").With("max", 100)
	}
	return v, nil
}

func hashPassword(ctx context.Context, pw string) (string, error) {
	h, err := auth.HashPassword(ctx, pw)
	if errors.Is(err, auth.ErrPasswordLength) {
		if utf8.RuneCountInString(pw) < auth.MinPasswordLen {
			return "", kit.Input("password", kit.ReasonTooShort, auth.ErrPasswordLength.Error()).With("min", auth.MinPasswordLen)
		}
		return "", kit.Input("password", kit.ReasonTooLong, auth.ErrPasswordLength.Error()).With("max", auth.MaxPasswordLen)
	}
	if err != nil {
		return "", hashErr(err)
	}
	return h, nil
}

// verifyPassword wraps auth.VerifyPassword, mapping overload to ErrBusy.
func verifyPassword(ctx context.Context, pw, phc string) (bool, error) {
	ok, err := auth.VerifyPassword(ctx, pw, phc)
	if err != nil {
		return false, hashErr(err)
	}
	return ok, nil
}

func hashErr(err error) error {
	if errors.Is(err, auth.ErrBusy) {
		return ErrBusy
	}
	return fmt.Errorf("password hashing: %w", err)
}
