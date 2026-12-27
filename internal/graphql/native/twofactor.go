package native

import (
	"context"
	"errors"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/graphql/gqlerr"
)

// gatedAllowed are the root fields open to a session that has to set up
// two-factor authentication: what signing in, signing out and the setup need.
// Every other field, new ones included, is refused until it is listed here.
var gatedAllowed = map[string]bool{
	"viewer": true, "setupStatus": true, "invite": true, "passwordReset": true, "twoFactorStatus": true,
	"__typename": true, "__schema": true, "__type": true,
	"login": true, "logout": true, "setup": true, "acceptInvite": true, "requestPasswordReset": true,
	"resetPassword": true, "verifyTwoFactor": true, "startTwoFactorSetup": true, "confirmTwoFactorSetup": true,
}

// twoFactorGate refuses a whole operation of a gated session when any of its
// root fields is not in gatedAllowed. API keys are never gated.
type twoFactorGate struct{}

var _ interface {
	graphql.HandlerExtension
	graphql.OperationContextMutator
} = twoFactorGate{}

func (twoFactorGate) ExtensionName() string                   { return "TwoFactorGate" }
func (twoFactorGate) Validate(graphql.ExecutableSchema) error { return nil }

func (twoFactorGate) MutateOperationContext(ctx context.Context, oc *graphql.OperationContext) *gqlerror.Error {
	a, ok := authn.ActorFrom(ctx)
	if !ok || !a.TwoFactorGated || oc.Operation == nil {
		return nil
	}
	allowed := true
	eachField(oc.Operation.SelectionSet, oc.Doc.Fragments, func(f *ast.Field) {
		allowed = allowed && gatedAllowed[f.Name]
	})
	if allowed {
		return nil
	}
	return gqlerr.TwoFactorRequired(ctx)
}

// signIn answers a password step: it sets the cookie of a new session, or
// passes on the challenge of a user with two-factor authentication.
func signIn(ctx context.Context, u account.User, session string, err error) (*SignInResult, error) {
	var challenge *account.ChallengeRequired
	if errors.As(err, &challenge) {
		return &SignInResult{TwoFactorChallenge: &challenge.Token}, nil
	}
	if err != nil {
		return nil, err
	}
	authn.SetSessionCookie(ctx, session)
	return &SignInResult{User: userOut(u)}, nil
}

// passwordError reports a wrong password of a signed-in user as an error of the
// password field: the client takes an authentication error for a lost session.
func passwordError(err error) error {
	if errors.Is(err, account.ErrInvalidCredentials) {
		return kit.Input("password", kit.ReasonMismatch, "password is incorrect")
	}
	return err
}

func twoFactorStatusOut(s account.TwoFactorStatus) *TwoFactorStatus {
	return &TwoFactorStatus{
		Available: s.Available, Enabled: s.Enabled, Required: s.Required,
		SetupRequired: s.SetupRequired, RecoveryCodesLeft: s.RecoveryCodesLeft,
	}
}

func twoFactorSetupOut(s account.TwoFactorSetup) *TwoFactorSetup {
	return &TwoFactorSetup{Secret: s.Secret, OtpauthURI: s.URI}
}
