package email

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/ratelimit"
)

// testSendTimeout bounds a test email: the admin waits for the answer, so a
// hung server must give its error before the browser gives up on the request
// (30 s).
const testSendTimeout = 20 * time.Second

var (
	// ErrOff means no SMTP server is configured.
	ErrOff = errors.New("email is not configured")
	// ErrRateLimited means the user sent too many test emails lately.
	ErrRateLimited = errors.New("too many test emails")
)

// SendError is a failed test email: Text is the server's reply or the
// network error, safe to show (see mail.SafeError).
type SendError struct{ Text string }

func (e *SendError) Error() string { return e.Text }

// Settings is what admins see of the email configuration: never the password,
// only whether a login is set.
type Settings struct {
	Enabled     bool
	Host        string
	Port        int
	TLS         string
	UsernameSet bool
	From        string
	// BaseURL starts every link in an email; BaseURLLocal reports that its
	// host works only on the server itself (localhost, a loopback address).
	BaseURL      string
	BaseURLLocal bool
}

// Settings returns the email configuration; with email off only the base URL
// is filled.
func (s *Service) Settings() Settings {
	out := Settings{BaseURL: s.opts.BaseURL, BaseURLLocal: baseURLLocal(s.opts.BaseURL)}
	if !s.Enabled() {
		return out
	}
	c := s.opts.SMTP
	out.Enabled = true
	out.Host, out.Port, out.TLS = c.Host, c.Port, string(c.TLS)
	out.UsernameSet = c.Username != ""
	out.From = c.From
	return out
}

// SendTest sends the test email to to right away, waiting up to 20 seconds.
// It is not stored in the outbox. A failed send gives a *SendError.
func (s *Service) SendTest(ctx context.Context, to, sentBy string) error {
	if !s.Enabled() {
		return ErrOff
	}
	msg, err := mail.Render(mail.KindTest, "en", to, mail.TestData{SentBy: sentBy, BaseURL: s.opts.BaseURL, SentAt: s.opts.Now()})
	if err != nil {
		return fmt.Errorf("render test email: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.testTimeout)
	defer cancel()
	log := s.opts.Logger.With("kind", string(mail.KindTest), "domain", domainOf(to))
	if err := s.opts.Sender.Send(ctx, msg); err != nil {
		safe := mail.SafeError(err)
		if safe == "" {
			safe = "sending failed"
		}
		log.Warn("test email failed", "error", redactAddresses(safe))
		return &SendError{Text: safe}
	}
	log.Info("test email sent")
	return nil
}

// SendTestAs is SendTest for the user userID, who may send five test emails
// in ten minutes (ErrRateLimited after that).
func (s *Service) SendTestAs(ctx context.Context, userID uuid.UUID, to, sentBy string) error {
	if !s.Enabled() {
		return ErrOff
	}
	key := userID.String()
	if !s.testLimit.Reserve(key) {
		return ErrRateLimited
	}
	// Every test email counts, sent or not.
	defer s.testLimit.Finish(key, true)
	return s.SendTest(ctx, to, sentBy)
}

// newTestLimit allows five test emails per user in ten minutes.
func newTestLimit(now func() time.Time) *ratelimit.Attempts {
	return ratelimit.NewAttempts(5, 10*time.Minute, now)
}

// baseURLLocal reports whether links built from base reach only the server
// itself.
func baseURLLocal(base string) bool {
	u, err := url.Parse(base)
	return err == nil && isLocalHost(u.Hostname())
}

// isLocalHost reports whether host is "localhost", a loopback address or an
// unspecified one (0.0.0.0, ::): links built from such a base URL work only
// on the server itself, if at all.
func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
