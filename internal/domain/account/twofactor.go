package account

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// totpIssuer names the account in an authenticator app.
const totpIssuer = "Yalkos"

// SetSecretKey sets the key that seals authenticator secrets; without one,
// two-factor authentication cannot be used. Set once at wiring.
func (s *Service) SetSecretKey(k *auth.SecretKey) { s.secretKey = k }

// TwoFactorStatus is the two-factor state of one user.
type TwoFactorStatus struct {
	// Available: the server has a secret key.
	Available bool
	Enabled   bool
	// Required by the workspace; SetupRequired: required and not yet on.
	Required          bool
	SetupRequired     bool
	RecoveryCodesLeft int
}

// TwoFactorStatus reports the two-factor state of userID.
func (s *Service) TwoFactorStatus(ctx context.Context, userID uuid.UUID) (TwoFactorStatus, error) {
	u, err := s.q.GetUserByID(ctx, userID)
	if err != nil {
		return TwoFactorStatus{}, fmt.Errorf("find user: %w", err)
	}
	w, err := s.q.GetWorkspace(ctx)
	if err != nil {
		return TwoFactorStatus{}, fmt.Errorf("get workspace: %w", err)
	}
	left, err := s.q.CountRecoveryCodesLeft(ctx, userID)
	if err != nil {
		return TwoFactorStatus{}, fmt.Errorf("count recovery codes: %w", err)
	}
	enabled := u.TotpEnabledAt != nil
	return TwoFactorStatus{
		Available:         s.secretKey != nil,
		Enabled:           enabled,
		Required:          w.RequireTwoFactor,
		SetupRequired:     w.RequireTwoFactor && !enabled,
		RecoveryCodesLeft: int(left),
	}, nil
}

// TwoFactorSetup is what an authenticator app needs: the URI for a QR code, or
// the base32 secret for typing it in.
type TwoFactorSetup struct {
	Secret string
	URI    string
}

// StartTwoFactorSetup checks the password and stores a new pending secret,
// which ConfirmTwoFactorSetup turns on.
func (s *Service) StartTwoFactorSetup(ctx context.Context, userID uuid.UUID, password string) (TwoFactorSetup, error) {
	var setup TwoFactorSetup
	err := s.withPassword(ctx, userID, password, func(_ pgx.Tx, tx *q.Queries, u q.User) error {
		if u.TotpEnabledAt != nil {
			return ErrTwoFactorEnabled
		}
		var err error
		setup, err = s.newPendingSecret(ctx, tx, u)
		return err
	})
	if err != nil {
		return TwoFactorSetup{}, err
	}
	return setup, nil
}

// ReplaceAuthenticator checks the password and a code of the current
// authenticator (or a recovery code), then stores a new pending secret. The
// current one keeps working until ConfirmTwoFactorSetup.
func (s *Service) ReplaceAuthenticator(ctx context.Context, userID uuid.UUID, password, code string) (TwoFactorSetup, error) {
	var setup TwoFactorSetup
	err := s.withPassword(ctx, userID, password, func(_ pgx.Tx, tx *q.Queries, u q.User) error {
		if u.TotpEnabledAt == nil {
			return ErrTwoFactorOff
		}
		if _, err := s.checkSecondFactor(ctx, tx, u, code, true); err != nil {
			return err
		}
		var err error
		setup, err = s.newPendingSecret(ctx, tx, u)
		return err
	})
	if err != nil {
		return TwoFactorSetup{}, err
	}
	return setup, nil
}

// ConfirmTwoFactorSetup turns the pending secret on with a code made from it.
// It ends every other session and sign-in in progress of the user and returns
// a new set of recovery codes, which cannot be read again.
func (s *Service) ConfirmTwoFactorSetup(ctx context.Context, userID uuid.UUID, code, keepSessionToken string) ([]string, error) {
	if s.secretKey == nil {
		return nil, ErrTwoFactorUnavailable
	}
	var codes []string
	err := s.limitCodeFailures(userID, func() error {
		return kit.InTxWith(ctx, s.pool, s.q, func(pgtx pgx.Tx, tx *q.Queries) error {
			u, err := tx.LockUser(ctx, userID)
			if err != nil {
				return fmt.Errorf("lock user: %w", err)
			}
			if u.TotpPendingSecret == nil {
				return ErrTwoFactorOff
			}
			secret, err := s.openSecret(u.ID, u.TotpPendingSecret)
			if err != nil {
				return err
			}
			now := s.now()
			step, ok := auth.VerifyTOTP(secret, code, now, 0)
			if !ok {
				return errWrongCode()
			}
			if err := tx.ConfirmTOTP(ctx, q.ConfirmTOTPParams{ID: userID, Now: now, Step: step}); err != nil {
				return fmt.Errorf("confirm secret: %w", err)
			}
			if codes, err = s.newRecoveryCodes(ctx, tx, userID); err != nil {
				return err
			}
			keep := auth.HashSecret(keepSessionToken)
			if err := tx.DeleteUserSessionsExcept(ctx, q.DeleteUserSessionsExceptParams{UserID: userID, Keep: keep}); err != nil {
				return fmt.Errorf("delete sessions: %w", err)
			}
			if err := tx.DeleteUserChallenges(ctx, userID); err != nil {
				return fmt.Errorf("delete challenges: %w", err)
			}
			event := "two_factor_on"
			if u.TotpSecret != nil {
				event = "authenticator_replaced"
			}
			return s.queueSecurityEmail(ctx, pgtx, tx, u, event, "")
		})
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// RegenerateRecoveryCodes replaces the recovery codes. It takes a code of the
// authenticator only.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, userID uuid.UUID, code string) ([]string, error) {
	if s.secretKey == nil {
		return nil, ErrTwoFactorUnavailable
	}
	var codes []string
	err := s.limitCodeFailures(userID, func() error {
		return kit.InTxWith(ctx, s.pool, s.q, func(pgtx pgx.Tx, tx *q.Queries) error {
			u, err := tx.LockUser(ctx, userID)
			if err != nil {
				return fmt.Errorf("lock user: %w", err)
			}
			if _, err := s.checkSecondFactor(ctx, tx, u, code, false); err != nil {
				return err
			}
			if codes, err = s.newRecoveryCodes(ctx, tx, userID); err != nil {
				return err
			}
			return s.queueSecurityEmail(ctx, pgtx, tx, u, "recovery_codes_new", "")
		})
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// DisableTwoFactor turns two-factor authentication off; it takes the password
// and a code or a recovery code.
func (s *Service) DisableTwoFactor(ctx context.Context, userID uuid.UUID, password, code string) error {
	return s.withPassword(ctx, userID, password, func(pgtx pgx.Tx, tx *q.Queries, u q.User) error {
		w, err := tx.GetWorkspace(ctx)
		if err != nil {
			return fmt.Errorf("get workspace: %w", err)
		}
		if w.RequireTwoFactor {
			return ErrTwoFactorEnforced
		}
		if _, err := s.checkSecondFactor(ctx, tx, u, code, true); err != nil {
			return err
		}
		if err := tx.ClearTOTP(ctx, userID); err != nil {
			return fmt.Errorf("clear secret: %w", err)
		}
		if err := tx.DeleteRecoveryCodes(ctx, userID); err != nil {
			return fmt.Errorf("delete recovery codes: %w", err)
		}
		if err := tx.DeleteUserChallenges(ctx, userID); err != nil {
			return fmt.Errorf("delete challenges: %w", err)
		}
		return s.queueSecurityEmail(ctx, pgtx, tx, u, "two_factor_off", "")
	})
}

// ResetTwoFactor turns two-factor authentication off for the user with email,
// without a password, a code or the secret key: the server operator's way to
// let someone back in. It ends their sessions. An unknown address returns
// ErrNoSuchUser; a user with nothing to reset returns ErrTwoFactorOff and is
// left as they are.
func (s *Service) ResetTwoFactor(ctx context.Context, email string) error {
	u, err := s.q.GetUserByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoSuchUser
	}
	if err != nil {
		return fmt.Errorf("find user: %w", err)
	}
	return s.resetTwoFactor(ctx, u.ID)
}

// ResetAllTwoFactor does what ResetTwoFactor does for every user of
// TwoFactorUsers, one transaction each. It returns the addresses of those
// reset, also when it fails part of the way.
func (s *Service) ResetAllTwoFactor(ctx context.Context) ([]string, error) {
	users, err := s.q.ListTwoFactorUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list two-factor users: %w", err)
	}
	var done []string
	for _, u := range users {
		err := s.resetTwoFactor(ctx, u.ID)
		// Turned off since the list was read: there is nothing to report.
		if errors.Is(err, ErrTwoFactorOff) {
			continue
		}
		if err != nil {
			return done, fmt.Errorf("reset %s: %w", u.Email, err)
		}
		done = append(done, u.Email)
	}
	return done, nil
}

// TwoFactorUsers returns the addresses of everyone with two-factor
// authentication on or being set up.
func (s *Service) TwoFactorUsers(ctx context.Context) ([]string, error) {
	users, err := s.q.ListTwoFactorUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list two-factor users: %w", err)
	}
	emails := make([]string, len(users))
	for i, u := range users {
		emails[i] = u.Email
	}
	return emails, nil
}

func (s *Service) resetTwoFactor(ctx context.Context, userID uuid.UUID) error {
	return kit.InTxWith(ctx, s.pool, s.q, func(pgtx pgx.Tx, tx *q.Queries) error {
		u, err := tx.LockUser(ctx, userID)
		if err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		if u.TotpEnabledAt == nil && u.TotpPendingSecret == nil {
			return ErrTwoFactorOff
		}
		if err := tx.ClearTOTP(ctx, userID); err != nil {
			return fmt.Errorf("clear secret: %w", err)
		}
		if err := tx.DeleteRecoveryCodes(ctx, userID); err != nil {
			return fmt.Errorf("delete recovery codes: %w", err)
		}
		if err := tx.DeleteUserChallenges(ctx, userID); err != nil {
			return fmt.Errorf("delete challenges: %w", err)
		}
		if err := tx.DeleteUserSessions(ctx, userID); err != nil {
			return fmt.Errorf("delete sessions: %w", err)
		}
		return s.queueSecurityEmail(ctx, pgtx, tx, u, "two_factor_reset", "")
	})
}

// SetTwoFactorRequired makes two-factor authentication mandatory for the
// workspace, or optional again. Owner only; to require it, the Owner must have
// it on.
func (s *Service) SetTwoFactorRequired(ctx context.Context, actor User, required bool) error {
	if actor.Role != RoleOwner {
		return ErrForbidden
	}
	if required && s.secretKey == nil {
		return ErrTwoFactorUnavailable
	}
	return s.inTx(ctx, func(tx *q.Queries) error {
		if required {
			// The lock keeps the Owner from turning their own off meanwhile.
			u, err := tx.LockUser(ctx, actor.ID)
			if err != nil {
				return fmt.Errorf("lock user: %w", err)
			}
			if u.TotpEnabledAt == nil {
				return ErrOwnerNeedsTwoFactor
			}
		}
		return tx.SetRequireTwoFactor(ctx, required)
	})
}

// CheckTwoFactorKey fails when the server cannot verify the codes it would ask
// for: ErrKeyMissing without a key while two-factor authentication is in use,
// ErrKeyMismatch with a key that does not open the stored secrets. Pending
// setups do not count.
func (s *Service) CheckTwoFactorKey(ctx context.Context) error {
	if s.secretKey == nil {
		enabled, err := s.q.AnyTwoFactorEnabled(ctx)
		if err != nil {
			return fmt.Errorf("check two-factor users: %w", err)
		}
		w, err := s.q.GetWorkspace(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("get workspace: %w", err)
		}
		if enabled || w.RequireTwoFactor {
			return ErrKeyMissing
		}
		return nil
	}
	row, err := s.q.OneEnabledTOTP(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read a two-factor secret: %w", err)
	}
	_, err = s.openSecret(row.ID, row.TotpSecret)
	return err
}

// checkSecondFactor accepts a code of the user's authenticator or, with
// allowRecovery, an unused recovery code, which it marks used. u must be the
// row locked by tx: the lock keeps two requests from both using one code.
func (s *Service) checkSecondFactor(ctx context.Context, tx *q.Queries, u q.User, code string, allowRecovery bool) (usedRecovery bool, err error) {
	if s.secretKey == nil {
		return false, ErrTwoFactorUnavailable
	}
	if u.TotpSecret == nil {
		return false, ErrTwoFactorOff
	}
	secret, err := s.openSecret(u.ID, u.TotpSecret)
	if err != nil {
		return false, err
	}
	var last int64
	if u.TotpLastStep != nil {
		last = *u.TotpLastStep
	}
	now := s.now()
	if step, ok := auth.VerifyTOTP(secret, code, now, last); ok {
		if err := tx.SetTOTPLastStep(ctx, q.SetTOTPLastStepParams{ID: u.ID, Step: step}); err != nil {
			return false, fmt.Errorf("store code step: %w", err)
		}
		return false, nil
	}
	normalized, ok := auth.NormalizeRecoveryCode(code)
	if !allowRecovery || !ok {
		return false, errWrongCode()
	}
	_, err = tx.MarkRecoveryCodeUsed(ctx, q.MarkRecoveryCodeUsedParams{
		UserID: u.ID, CodeHash: s.secretKey.MAC([]byte(normalized)), Now: now,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errWrongCode()
	}
	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}
	return true, nil
}

// withPassword checks the user's password and runs fn in a transaction that
// holds the user's row lock. Wrong passwords and codes count against the limit.
func (s *Service) withPassword(ctx context.Context, userID uuid.UUID, password string, fn func(pgx.Tx, *q.Queries, q.User) error) error {
	if s.secretKey == nil {
		return ErrTwoFactorUnavailable
	}
	return s.limitCodeFailures(userID, func() error {
		u, err := s.q.GetUserByID(ctx, userID)
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}
		ok, err := verifyPassword(ctx, password, u.PasswordHash)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidCredentials
		}
		return kit.InTxWith(ctx, s.pool, s.q, func(pgtx pgx.Tx, tx *q.Queries) error {
			cur, err := s.lockUnchanged(ctx, tx, u)
			if err != nil {
				return err
			}
			return fn(pgtx, tx, cur)
		})
	})
}

// limitCodeFailures runs one password or code check of userID against
// codeFails; only a wrong password or code counts.
func (s *Service) limitCodeFailures(userID uuid.UUID, check func() error) error {
	key := userID.String()
	if !s.codeFails.Reserve(key) {
		return ErrRateLimited
	}
	failed := false
	defer func() { s.codeFails.Finish(key, failed) }()
	err := check()
	failed = errors.Is(err, ErrInvalidCredentials) || isWrongCode(err)
	return err
}

func errWrongCode() error { return kit.Input("code", kit.ReasonMismatch, "code is incorrect") }

func isWrongCode(err error) bool {
	var ie *kit.InputError
	return errors.As(err, &ie) && ie.Field == "code" && ie.Reason == kit.ReasonMismatch
}

// openSecret opens a secret sealed for userID.
func (s *Service) openSecret(userID uuid.UUID, sealed []byte) ([]byte, error) {
	secret, err := s.secretKey.Open(sealed, userID[:])
	if err != nil {
		return nil, ErrKeyMismatch
	}
	return secret, nil
}

func (s *Service) newPendingSecret(ctx context.Context, tx *q.Queries, u q.User) (TwoFactorSetup, error) {
	raw, b32 := auth.NewTOTPSecret()
	if err := tx.SetPendingTOTP(ctx, q.SetPendingTOTPParams{ID: u.ID, Secret: s.secretKey.Seal(raw, u.ID[:])}); err != nil {
		return TwoFactorSetup{}, fmt.Errorf("store pending secret: %w", err)
	}
	return TwoFactorSetup{Secret: b32, URI: auth.TOTPURI(totpIssuer, u.Email, b32)}, nil
}

// newRecoveryCodes replaces the user's recovery codes and returns the new ones.
func (s *Service) newRecoveryCodes(ctx context.Context, tx *q.Queries, userID uuid.UUID) ([]string, error) {
	if err := tx.DeleteRecoveryCodes(ctx, userID); err != nil {
		return nil, fmt.Errorf("delete recovery codes: %w", err)
	}
	codes := auth.NewRecoveryCodes()
	for _, c := range codes {
		normalized, ok := auth.NormalizeRecoveryCode(c)
		if !ok {
			return nil, errors.New("generated an invalid recovery code")
		}
		if err := tx.InsertRecoveryCode(ctx, q.InsertRecoveryCodeParams{UserID: userID, CodeHash: s.secretKey.MAC([]byte(normalized))}); err != nil {
			return nil, fmt.Errorf("store recovery code: %w", err)
		}
	}
	return codes, nil
}
