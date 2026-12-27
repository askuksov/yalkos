package account

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	// challengeTTL is how long the code step of a sign-in may take.
	challengeTTL = 5 * time.Minute
	// maxChallengeFailures wrong codes end a challenge.
	maxChallengeFailures = 5
)

// ChallengeRequired is returned instead of a session when the user has
// two-factor authentication on: VerifyTwoFactor trades Token and a code for
// the session.
type ChallengeRequired struct{ Token string }

func (*ChallengeRequired) Error() string { return "two-factor code required" }

// VerifyResult is a completed two-step sign-in.
type VerifyResult struct {
	User    User
	Session string
	// RecoveryCodesLeft is set when a recovery code was used.
	RecoveryCodesLeft *int
}

// VerifyTwoFactor finishes the sign-in that returned challenge, with a code of
// the authenticator or a recovery code. An unknown, used or expired challenge
// gives ErrChallengeInvalid; wrong codes count against the challenge and the
// user.
func (s *Service) VerifyTwoFactor(ctx context.Context, challenge, code, ip string) (VerifyResult, error) {
	hash := auth.HashSecret(challenge)
	// Read first for the user, whose limit applies and whose row is locked
	// before the challenge.
	pre, err := s.q.GetChallengeForUpdate(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return VerifyResult{}, ErrChallengeInvalid
	}
	if err != nil {
		return VerifyResult{}, fmt.Errorf("find challenge: %w", err)
	}

	var res VerifyResult
	err = s.limitCodeFailures(pre.UserID, func() error {
		// A wrong code is kept apart so that counting it is committed.
		var wrong error
		err := kit.InTxWith(ctx, s.pool, s.q, func(pgtx pgx.Tx, tx *q.Queries) error {
			u, err := tx.LockUser(ctx, pre.UserID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrChallengeInvalid
			}
			if err != nil {
				return fmt.Errorf("lock user: %w", err)
			}
			c, err := tx.GetChallengeForUpdate(ctx, hash)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrChallengeInvalid
			}
			if err != nil {
				return fmt.Errorf("lock challenge: %w", err)
			}
			if !c.ExpiresAt.After(s.now()) || u.Disabled || u.TotpEnabledAt == nil {
				return ErrChallengeInvalid
			}
			usedRecovery, err := s.checkSecondFactor(ctx, tx, u, code, true)
			if isWrongCode(err) {
				wrong = err
				return failChallenge(ctx, tx, hash)
			}
			if err != nil {
				return err
			}
			if err := tx.DeleteChallenge(ctx, hash); err != nil {
				return fmt.Errorf("delete challenge: %w", err)
			}
			if usedRecovery {
				n, err := tx.CountRecoveryCodesLeft(ctx, u.ID)
				if err != nil {
					return fmt.Errorf("count recovery codes: %w", err)
				}
				left := int(n)
				res.RecoveryCodesLeft = &left
				if err := s.queueSecurityEmail(ctx, pgtx, tx, u, "recovery_sign_in", ip); err != nil {
					return err
				}
			}
			res.User = toUser(u)
			res.Session, err = s.newSession(ctx, tx, u.ID)
			return err
		})
		if err != nil {
			return err
		}
		return wrong
	})
	if err != nil {
		return VerifyResult{}, err
	}
	return res, nil
}

// failChallenge counts one wrong code and ends the challenge at the limit.
func failChallenge(ctx context.Context, tx *q.Queries, hash []byte) error {
	failures, err := tx.FailChallenge(ctx, hash)
	if err != nil {
		return fmt.Errorf("count failed code: %w", err)
	}
	if failures < maxChallengeFailures {
		return nil
	}
	if err := tx.DeleteChallenge(ctx, hash); err != nil {
		return fmt.Errorf("delete challenge: %w", err)
	}
	return nil
}

// newChallenge stores a challenge for userID and returns its token. Expired
// challenges are removed on the way.
func (s *Service) newChallenge(ctx context.Context, tx *q.Queries, userID uuid.UUID) (string, error) {
	now := s.now()
	if err := tx.DeleteExpiredChallenges(ctx, now); err != nil {
		return "", fmt.Errorf("delete expired challenges: %w", err)
	}
	token, hash := auth.NewToken()
	if err := tx.CreateChallenge(ctx, q.CreateChallengeParams{
		TokenHash: hash, UserID: userID, CreatedAt: now, ExpiresAt: now.Add(challengeTTL),
	}); err != nil {
		return "", fmt.Errorf("create challenge: %w", err)
	}
	return token, nil
}
