// Package email keeps the outbox of outgoing email: a message is stored with
// its job in the transaction of the change that causes it and sent by a River
// worker, with retries, as long as the link it carries still works.
package email

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/ratelimit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Inserter queues River jobs in a caller's transaction; *river.Client[pgx.Tx]
// implements it.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Options configure the service.
type Options struct {
	// Sender delivers messages; nil turns email off.
	Sender mail.Sender
	// SMTP is the server configuration, shown to admins.
	SMTP config.SMTP
	// BaseURL is the public address links in emails start with.
	BaseURL string
	Now     func() time.Time
	Logger  *slog.Logger
}

// Outgoing is a rendered message to queue and what its link points to: an
// invite or a password reset. While the message waits, a revoked, used or
// expired target cancels it. Notification and security emails point to
// neither.
type Outgoing struct {
	Kind            mail.Kind
	Message         mail.Message
	InviteID        *uuid.UUID
	PasswordResetID *uuid.UUID
}

// Service stores outgoing email and sends it through the queue's worker.
type Service struct {
	pool  *pgxpool.Pool
	q     *q.Queries
	opts  Options
	queue Inserter
	// testLimit bounds the test emails of each user.
	testLimit *ratelimit.Attempts
	// testTimeout bounds one test email (testSendTimeout).
	testTimeout time.Duration
}

// New builds the service.
func New(pool *pgxpool.Pool, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	opts.BaseURL = strings.TrimSuffix(opts.BaseURL, "/")
	return &Service{pool: pool, q: q.New(pool), opts: opts, testLimit: newTestLimit(opts.Now), testTimeout: testSendTimeout}
}

// SetQueue sets the job queue after construction (the queue's worker needs the
// service first).
func (s *Service) SetQueue(queue Inserter) { s.queue = queue }

// Enabled reports whether email can be sent.
func (s *Service) Enabled() bool { return s.opts.Sender != nil }

// errNoQueue reports a service with a sender but no queue: a wiring mistake.
var errNoQueue = errors.New("email queue is not set")

// Queue stores the message and its job in the caller's transaction, so the
// email exists only if the change that causes it commits. With email off it
// stores nothing and returns false.
func (s *Service) Queue(ctx context.Context, tx pgx.Tx, db *q.Queries, o Outgoing) (bool, error) {
	if !s.Enabled() {
		return false, nil
	}
	if s.queue == nil {
		return false, errNoQueue
	}
	if err := o.check(); err != nil {
		return false, err
	}
	m := o.Message
	id, err := db.CreateEmailMessage(ctx, q.CreateEmailMessageParams{
		Kind: string(o.Kind), Recipient: m.To, Subject: m.Subject, BodyText: &m.Text, BodyHtml: &m.HTML,
		InviteID: o.InviteID, PasswordResetID: o.PasswordResetID, CreatedAt: s.opts.Now(),
	})
	if err != nil {
		return false, fmt.Errorf("create email message: %w", err)
	}
	if _, err := s.queue.InsertTx(ctx, tx, SendArgs{MessageID: id}, nil); err != nil {
		return false, fmt.Errorf("queue email: %w", err)
	}
	// The caller's transaction may still roll back: this records only that
	// the message was stored in it.
	s.opts.Logger.Debug("email stored", "id", id, "kind", string(o.Kind), "domain", domainOf(m.To))
	return true, nil
}

// check reports an outgoing message whose kind and link disagree: an invite
// email points to an invite, a reset email to a password reset, a
// notification or security email to nothing, and no other kind is stored.
func (o Outgoing) check() error {
	switch o.Kind {
	case mail.KindInvite:
		if o.InviteID == nil || o.PasswordResetID != nil {
			return errors.New("an invite email needs its invite and nothing else")
		}
	case mail.KindPasswordReset:
		if o.PasswordResetID == nil || o.InviteID != nil {
			return errors.New("a password reset email needs its reset and nothing else")
		}
	case mail.KindNotification:
		if o.InviteID != nil || o.PasswordResetID != nil {
			return errors.New("a notification email points to no invite and no reset")
		}
	case mail.KindSecurity:
		if o.InviteID != nil || o.PasswordResetID != nil {
			return errors.New("a security email points to no invite and no reset")
		}
	default:
		return fmt.Errorf("email kind %q cannot be queued", o.Kind)
	}
	return nil
}

// domainOf is the part of an address after the last "@": logs name only the
// recipient's domain.
func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[i+1:]
	}
	return ""
}

// localPart matches the part of an email address before "@": a quoted
// string or a run of the characters a dot-atom allows (with non-ASCII
// letters, marks and digits).
var localPart = regexp.MustCompile("\"[^\"]*\"@|[\\p{L}\\p{M}\\p{N}.!#$%&'*+/=?^_`{|}~-]+@")

// redactAddresses drops the local part of every address in s ("ann@x.org"
// becomes "@x.org"). SMTP replies often quote the recipient; the full text
// is kept for admins, logs get this.
func redactAddresses(s string) string { return localPart.ReplaceAllString(s, "@") }
