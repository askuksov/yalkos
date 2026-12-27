package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/store/q"
)

// resetTTL is how long a password reset link works.
const resetTTL = time.Hour

// resetWork bounds the background work of one reset request, which also
// bounds how long a shutdown waits for it.
const resetWork = 10 * time.Second

// maxResetJobs is how many reset requests may run in the background at once;
// requests beyond it are dropped with the same answer.
const maxResetJobs = 16

// RequestPasswordReset emails a password reset link to addr when it belongs
// to an enabled user. The answer does not tell whether it does: a well-formed
// address always gets nil, except when the client is rate limited
// (ErrRateLimited) or email is off (ErrEmailOff). Requests over the per-address
// limit, and requests while too many run in the background, are dropped
// silently. The lookup and the email run in the background, so the response
// time does not depend on the account either.
func (s *Service) RequestPasswordReset(ctx context.Context, addr, ip string) error {
	mailer := s.mailerOn()
	if mailer == nil {
		return ErrEmailOff
	}
	addr, err := validateEmail(addr)
	if err != nil {
		return err
	}
	netKey := clientNet(ip)
	if !s.resetIP.Reserve(netKey) {
		return ErrRateLimited
	}
	s.resetIP.Finish(netKey, true)
	emailKey := strings.ToLower(addr)
	if !s.resetEmail.Reserve(emailKey) {
		return nil
	}
	s.resetEmail.Finish(emailKey, true)

	select {
	case s.resetJobs <- struct{}{}:
	default:
		// Too much at once: dropped, and the answer stays the same.
		return nil
	}
	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resetWork)
	s.background(func() {
		defer func() { <-s.resetJobs }()
		defer cancel()
		if err := s.queuePasswordReset(bgCtx, mailer, addr); err != nil {
			// No address in the log: it would tell which accounts exist.
			s.log().Error("password reset email not queued", slog.String("error", err.Error()))
		}
	})
	return nil
}

// queuePasswordReset replaces the earlier resets of the user with addr by a
// new one and queues its email. Unknown addresses and disabled users get
// nothing.
func (s *Service) queuePasswordReset(ctx context.Context, mailer Mailer, addr string) error {
	token, hash := auth.NewToken()
	return kit.InTxWith(ctx, s.pool, s.q, func(tx pgx.Tx, db *q.Queries) error {
		found, err := db.GetUserByEmail(ctx, addr)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}
		u, err := db.LockUser(ctx, found.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		if u.Disabled {
			return nil
		}
		// Only the newest link works; the emails of the earlier ones go
		// with them.
		if err := db.DeleteUserPasswordResets(ctx, u.ID); err != nil {
			return fmt.Errorf("delete earlier resets: %w", err)
		}
		now := s.now()
		id, err := db.CreatePasswordReset(ctx, q.CreatePasswordResetParams{
			UserID: u.ID, TokenHash: hash, CreatedAt: now, ExpiresAt: now.Add(resetTTL),
		})
		if err != nil {
			return fmt.Errorf("create reset: %w", err)
		}
		msg, err := mail.Render(mail.KindPasswordReset, "en", u.Email, mail.ResetData{
			URL: s.baseURL + "/reset-password/" + token, BaseURL: s.baseURL, ValidMinutes: int(resetTTL / time.Minute),
		})
		if err != nil {
			return fmt.Errorf("render reset email: %w", err)
		}
		if _, err := mailer.Queue(ctx, tx, db, email.Outgoing{Kind: mail.KindPasswordReset, Message: msg, PasswordResetID: &id}); err != nil {
			return fmt.Errorf("queue reset email: %w", err)
		}
		return nil
	})
}

// PasswordResetValid reports whether a reset link can still be used: known,
// unused, not expired and of an enabled user.
func (s *Service) PasswordResetValid(ctx context.Context, token string) (bool, error) {
	r, err := s.q.GetPasswordReset(ctx, auth.HashSecret(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find password reset: %w", err)
	}
	return s.resetUsable(r.UsedAt, r.ExpiresAt) && !r.UserDisabled, nil
}

// ResetPasswordWithToken sets a new password with a reset link, marks the
// link used, deletes the user's other links and sessions and signs the user
// in. API keys stay. Unknown, used and expired links and links of disabled
// users all return ErrResetInvalid. For a user with two-factor authentication
// on, the password changes and sessions end all the same, but none is opened:
// the error is a *ChallengeRequired.
func (s *Service) ResetPasswordWithToken(ctx context.Context, token, password string) (User, string, error) {
	tokenHash := auth.HashSecret(token)
	// Cheap check first, so a random token costs no password hash.
	pre, err := s.q.GetPasswordReset(ctx, tokenHash)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!s.resetUsable(pre.UsedAt, pre.ExpiresAt) || pre.UserDisabled)) {
		return User{}, "", ErrResetInvalid
	}
	if err != nil {
		return User{}, "", fmt.Errorf("find password reset: %w", err)
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return User{}, "", err
	}

	var user User
	var session, challenge string
	err = s.inTx(ctx, func(tx *q.Queries) error {
		// The user first, then the reset: the order every change of the
		// user's resets takes, so concurrent ones cannot deadlock.
		u, err := tx.LockUser(ctx, pre.UserID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetInvalid
		}
		if err != nil {
			return err
		}
		r, err := tx.GetPasswordResetForUpdate(ctx, tokenHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetInvalid
		}
		if err != nil {
			return err
		}
		if !s.resetUsable(r.UsedAt, r.ExpiresAt) || u.Disabled || r.UserID != u.ID {
			return ErrResetInvalid
		}
		if err := tx.UpdateUserPassword(ctx, q.UpdateUserPasswordParams{ID: u.ID, PasswordHash: hash}); err != nil {
			return err
		}
		if err := tx.DeleteUserSessions(ctx, u.ID); err != nil {
			return err
		}
		if err := tx.DeleteUserChallenges(ctx, u.ID); err != nil {
			return err
		}
		// Marked used rather than deleted: the email worker then drops its
		// email if it is still waiting.
		if err := tx.MarkPasswordResetUsed(ctx, q.MarkPasswordResetUsedParams{ID: r.ID, Now: s.now()}); err != nil {
			return err
		}
		if err := tx.DeleteOtherPasswordResets(ctx, q.DeleteOtherPasswordResetsParams{UserID: u.ID, Keep: r.ID}); err != nil {
			return err
		}
		if u.TotpEnabledAt != nil {
			challenge, err = s.newChallenge(ctx, tx, u.ID)
			return err
		}
		user = toUser(u)
		session, err = s.newSession(ctx, tx, u.ID)
		return err
	})
	if errors.Is(err, ErrResetInvalid) {
		return User{}, "", err
	}
	if err != nil {
		return User{}, "", fmt.Errorf("reset password: %w", err)
	}
	if challenge != "" {
		return User{}, "", &ChallengeRequired{Token: challenge}
	}
	return user, session, nil
}

func (s *Service) resetUsable(usedAt *time.Time, expiresAt time.Time) bool {
	return usedAt == nil && expiresAt.After(s.now())
}
