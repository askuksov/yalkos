package account

import (
	"errors"

	"github.com/askuksov/yalkos/internal/domain/kit"
)

// Errors returned by the service; the API layer maps them to GraphQL error codes.
var (
	ErrSetupRequired      = errors.New("setup required")
	ErrAlreadySetUp       = errors.New("already set up")
	ErrInvalidSetupCode   = errors.New("invalid setup code")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrRateLimited        = errors.New("too many attempts")
	ErrForbidden          = kit.ErrForbidden
	ErrInviteInvalid      = errors.New("invite is invalid or expired")
	ErrUnauthenticated    = errors.New("authentication required")
	ErrNoSuchUser         = errors.New("no such user")
	ErrBusy               = errors.New("server is busy")
	ErrResetInvalid       = errors.New("password reset link is invalid or has expired")
	ErrEmailOff           = errors.New("email is not configured")
	// ErrSessionRequired: credential management needs a signed-in browser session, not an API key.
	ErrSessionRequired = errors.New("signed-in session required")

	// Two-factor authentication.
	ErrTwoFactorUnavailable = errors.New("server has no secret key")
	ErrTwoFactorEnabled     = errors.New("two-factor authentication is already on")
	ErrTwoFactorOff         = errors.New("two-factor authentication is not on and no setup is pending")
	ErrTwoFactorEnforced    = errors.New("two-factor authentication is required in this workspace and cannot be turned off")
	ErrOwnerNeedsTwoFactor  = errors.New("turn on two-factor authentication for your own account first")
	// ErrChallengeInvalid: the sign-in waiting for a code is unknown or over.
	ErrChallengeInvalid = errors.New("sign-in has expired, start again")
	// Startup checks of the secret key, see CheckTwoFactorKey.
	ErrKeyMissing  = errors.New("two-factor authentication is in use but SECRET_KEY_FILE is not set")
	ErrKeyMismatch = errors.New("SECRET_KEY_FILE does not match the key 2FA secrets were encrypted with")
)

// InputError reports an invalid input field (shared with other domains).
type InputError = kit.InputError
