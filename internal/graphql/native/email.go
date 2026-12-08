package native

import (
	"context"
	"strings"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
)

// adminActor is actor() restricted to owners and admins, by session or API key.
func adminActor(ctx context.Context) (*authn.Actor, error) {
	a, err := actor(ctx)
	if err != nil {
		return nil, err
	}
	if !a.User.IsAdmin() {
		return nil, kit.ErrForbidden
	}
	return a, nil
}

// emailSettingsOut leaves the SMTP fields null when email is off.
func emailSettingsOut(s email.Settings) *EmailSettings {
	out := &EmailSettings{Enabled: s.Enabled, UsernameSet: s.UsernameSet, BaseURL: s.BaseURL, BaseURLIsLocal: s.BaseURLLocal}
	if !s.Enabled {
		return out
	}
	tls := SMTPTLS(strings.ToUpper(s.TLS))
	out.Host, out.Port, out.TLS, out.From = &s.Host, &s.Port, &tls, &s.From
	return out
}
