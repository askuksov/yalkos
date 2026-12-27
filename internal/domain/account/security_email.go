package account

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/store/q"
)

// queueSecurityEmail tells u about a change of their two-factor settings, or a
// sign-in with a recovery code, in the transaction of that event. ip is shown
// for a sign-in only. With email off it does nothing.
func (s *Service) queueSecurityEmail(ctx context.Context, tx pgx.Tx, db *q.Queries, u q.User, event string, ip string) error {
	mailer := s.mailerOn()
	if mailer == nil {
		return nil
	}
	msg, err := mail.Render(mail.KindSecurity, "en", u.Email, mail.SecurityData{
		Event: event, At: s.now(), IP: ip, SettingsURL: s.baseURL + "/settings/security", BaseURL: s.baseURL,
	})
	if err != nil {
		return fmt.Errorf("render security email: %w", err)
	}
	if _, err := mailer.Queue(ctx, tx, db, email.Outgoing{Kind: mail.KindSecurity, Message: msg}); err != nil {
		return fmt.Errorf("queue security email: %w", err)
	}
	return nil
}
