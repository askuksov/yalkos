// Package gqlerr builds GraphQL errors in the shape Linear's API uses
// (extensions.code / type / userError) for both Yalkos endpoints.
package gqlerr

import (
	"context"
	"errors"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/notification"
)

// CodeInternal marks errors whose details must stay in server logs.
const CodeInternal = "INTERNAL_ERROR"

func newErr(ctx context.Context, msg, code, typ string, user bool) *gqlerror.Error {
	return &gqlerror.Error{
		Path:    graphql.GetPath(ctx),
		Message: msg,
		Extensions: map[string]any{
			"code":      code,
			"type":      typ,
			"userError": user,
		},
	}
}

// Unauthenticated is returned when a request has no valid credentials.
func Unauthenticated(ctx context.Context) *gqlerror.Error {
	return newErr(ctx, "Authentication required", "AUTHENTICATION_ERROR", "authentication error", true)
}

// TwoFactorRequired is returned when a session that has to set up two-factor
// authentication asks for anything else.
func TwoFactorRequired(ctx context.Context) *gqlerror.Error {
	return newErr(ctx, "Set up two-factor authentication to continue.", "TWO_FACTOR_REQUIRED", "forbidden", true)
}

// From maps a domain error to a GraphQL error. Unknown errors become
// INTERNAL_ERROR with a generic message.
func From(ctx context.Context, err error) *gqlerror.Error {
	var ie *kit.InputError
	var nf kit.NotFoundError
	switch {
	case errors.As(err, &ie):
		e := newErr(ctx, ie.Msg, "INVALID_INPUT", "invalid input", true)
		e.Extensions["field"] = ie.Field
		e.Extensions["reason"] = string(ie.Reason)
		if len(ie.Params) > 0 {
			e.Extensions["params"] = ie.Params
		}
		return e
	case errors.As(err, &nf):
		return newErr(ctx, nf.Error(), "NOT_FOUND", "not found", true)
	case errors.Is(err, account.ErrUnauthenticated):
		return Unauthenticated(ctx)
	case errors.Is(err, account.ErrInvalidCredentials):
		return newErr(ctx, "Invalid email or password", "AUTHENTICATION_ERROR", "authentication error", true)
	case errors.Is(err, account.ErrInvalidSetupCode):
		e := newErr(ctx, "Invalid setup code", "INVALID_INPUT", "invalid input", true)
		e.Extensions["field"] = "code"
		e.Extensions["reason"] = string(kit.ReasonMismatch)
		return e
	case errors.Is(err, account.ErrSessionRequired):
		return newErr(ctx, "This action needs a signed-in session; API keys cannot manage keys, passwords or invites", "FORBIDDEN", "forbidden", true)
	case errors.Is(err, kit.ErrForbidden):
		return newErr(ctx, "You do not have permission to do this", "FORBIDDEN", "forbidden", true)
	case errors.Is(err, account.ErrRateLimited), errors.Is(err, email.ErrRateLimited):
		return newErr(ctx, "Too many attempts. Try again in a few minutes.", "RATE_LIMITED", "ratelimited", true)
	case errors.Is(err, account.ErrBusy):
		return newErr(ctx, "Server is busy. Try again in a moment.", "RATE_LIMITED", "ratelimited", true)
	case errors.Is(err, account.ErrSetupRequired):
		return newErr(ctx, "Setup required", "SETUP_REQUIRED", "setup required", true)
	case errors.Is(err, account.ErrAlreadySetUp):
		return newErr(ctx, "This instance is already set up", "ALREADY_SET_UP", "invalid input", true)
	case errors.Is(err, kit.ErrStartOver):
		return newErr(ctx, "This changed while saving. Try again.", "CONFLICT", "lock timeout", true)
	case errors.Is(err, account.ErrInviteInvalid):
		return newErr(ctx, "This invite link is invalid or has expired.", "INVITE_INVALID", "invalid input", true)
	case errors.Is(err, account.ErrResetInvalid):
		return newErr(ctx, "This password reset link is invalid or has expired.", "RESET_LINK_INVALID", "invalid input", true)
	case errors.Is(err, account.ErrChallengeInvalid):
		return newErr(ctx, "This sign-in has expired. Sign in again.", "SIGN_IN_EXPIRED", "authentication error", true)
	case errors.Is(err, account.ErrTwoFactorUnavailable):
		return newErr(ctx, "Two-factor authentication is not available on this server.", "TWO_FACTOR_UNAVAILABLE", "invalid input", true)
	case errors.Is(err, account.ErrTwoFactorEnabled):
		return newErr(ctx, "Two-factor authentication is already on.", "CONFLICT", "invalid input", true)
	case errors.Is(err, account.ErrTwoFactorOff):
		return newErr(ctx, "Two-factor authentication is not on and no setup is pending.", "CONFLICT", "invalid input", true)
	case errors.Is(err, account.ErrTwoFactorEnforced):
		return newErr(ctx, "Two-factor authentication is required in this workspace and cannot be turned off.", "FORBIDDEN", "forbidden", true)
	case errors.Is(err, account.ErrOwnerNeedsTwoFactor):
		return newErr(ctx, "Turn on two-factor authentication for your own account first.", "FORBIDDEN", "forbidden", true)
	case errors.Is(err, notification.ErrTelegramOff):
		return newErr(ctx, "Telegram is not configured on this server.", "TELEGRAM_NOT_CONFIGURED", "invalid input", true)
	case errors.Is(err, account.ErrEmailOff), errors.Is(err, email.ErrOff):
		return newErr(ctx, "Email is not configured on this server.", "EMAIL_NOT_CONFIGURED", "invalid input", true)
	default:
		return newErr(ctx, "Internal error", CodeInternal, "internal error", false)
	}
}

// Presenter is a gqlgen error presenter: resolvers return plain errors, this
// turns them into coded GraphQL errors and logs internal ones.
func Presenter(logf func(ctx context.Context, err error)) graphql.ErrorPresenterFunc {
	return func(ctx context.Context, err error) *gqlerror.Error {
		var gerr *gqlerror.Error
		if errors.As(err, &gerr) && gerr.Err == nil {
			// Already a GraphQL error (parse/validation or built by us).
			return gerr
		}
		cause := err
		if gerr != nil && gerr.Err != nil {
			cause = gerr.Err
		}
		out := From(ctx, cause)
		if f, ok := out.Extensions["field"].(string); ok && f == "" && gerr != nil {
			// Scalar errors (e.g. a bad Date) know no field: take it from the input path.
			out.Extensions["field"] = lastName(gerr.Path)
		}
		if out.Extensions["code"] == CodeInternal {
			logf(ctx, cause)
		}
		return out
	}
}

// lastName returns the last field name in path, or "" if it has none.
func lastName(path ast.Path) string {
	for i := len(path) - 1; i >= 0; i-- {
		if n, ok := path[i].(ast.PathName); ok {
			return string(n)
		}
	}
	return ""
}
