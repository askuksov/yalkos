package email

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	// KindSend is the River job kind that sends one stored message.
	KindSend = "email_send"
	// QueueEmail is the River queue of outgoing email.
	QueueEmail = "email"

	// maxAttempts counts the first attempt and the retries after DefaultDelays.
	maxAttempts = 5
	workers     = 2
	// jobTimeout bounds one attempt; the SMTP sender stops at 30 s.
	jobTimeout = 45 * time.Second
	// recordTimeout bounds recording an outcome; it runs detached from the
	// attempt's deadline.
	recordTimeout = 3 * time.Second
	// rescueAfter is how long a job may stay running before River's rescuer
	// takes it back; River requires it above the job timeout.
	rescueAfter = 2 * time.Minute
)

// Message statuses.
const (
	statusPending  = "pending"
	statusRetrying = "retrying"
	statusSent     = "sent"
	statusFailed   = "failed"
)

// DefaultDelays are the waits after the first, second, third and fourth
// failed attempt; the fifth failure is final.
var DefaultDelays = []time.Duration{time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour}

// SendArgs are the arguments of a send job.
type SendArgs struct {
	MessageID uuid.UUID `json:"messageId"`
}

// Kind implements river.JobArgs.
func (SendArgs) Kind() string { return KindSend }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SendArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueEmail, MaxAttempts: maxAttempts}
}

// Worker sends stored messages: one attempt per job run.
type Worker struct {
	river.WorkerDefaults[SendArgs]
	Service *Service
	// Delays are the waits after failed attempts, indexed by the number of
	// failures so far; DefaultDelays when empty.
	Delays []time.Duration
}

// Timeout implements river.Worker.
func (*Worker) Timeout(*river.Job[SendArgs]) time.Duration { return jobTimeout }

// NextRetry implements river.Worker.
func (w *Worker) NextRetry(job *river.Job[SendArgs]) time.Time { return w.retryAt(job) }

// retryAt is when a job that just failed is tried again: the wait after this
// many failures, counted from the start of the attempt. len(job.Errors) does
// not include the current failure yet.
func (w *Worker) retryAt(job *river.Job[SendArgs]) time.Time {
	delays := w.Delays
	if len(delays) == 0 {
		delays = DefaultDelays
	}
	from := time.Now()
	if job.AttemptedAt != nil {
		from = *job.AttemptedAt
	}
	return from.Add(delays[min(len(job.Errors), len(delays)-1)])
}

// errNoSender reports a worker running while email is off.
var errNoSender = errors.New("email sending is not configured")

// Work makes one attempt. A deleted or already finished message ends the job
// quietly; a message whose invite or password reset no longer works, and a
// notification to a disabled person, is canceled unsent. The outcome is recorded before the job reports, even after
// the job timeout; a failed attempt returns an error so that River retries,
// and the last one marks the message failed.
func (w *Worker) Work(ctx context.Context, job *river.Job[SendArgs]) error {
	s := w.Service
	id := job.Args.MessageID
	m, err := s.q.GetEmailForSend(ctx, q.GetEmailForSendParams{ID: id, Now: s.opts.Now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get email message: %w", err)
	}
	if m.Status != statusPending && m.Status != statusRetrying {
		return nil
	}
	log := s.opts.Logger.With("id", id, "kind", m.Kind, "domain", domainOf(m.Recipient))
	if !m.Live {
		n, err := s.q.CancelEmail(ctx, q.CancelEmailParams{ID: id, Now: s.opts.Now()})
		if err != nil {
			return fmt.Errorf("cancel email message: %w", err)
		}
		if n > 0 {
			reason := "link no longer valid"
			if m.Kind == string(mail.KindNotification) {
				reason = "recipient disabled"
			}
			log.Info("email canceled", "reason", reason)
		}
		return nil
	}
	if s.opts.Sender == nil {
		return errNoSender
	}
	attemptedAt := s.opts.Now()
	sendErr := s.opts.Sender.Send(ctx, mail.Message{
		To: m.Recipient, Subject: m.Subject, Text: deref(m.BodyText), HTML: deref(m.BodyHtml),
	})
	// A stopped client cancels the context: the failed attempt is not
	// recorded, River puts the job back. A message that went out is recorded
	// regardless, so it is not sent twice.
	if cerr := ctx.Err(); sendErr != nil && cerr != nil && !errors.Is(cerr, context.DeadlineExceeded) {
		return cerr
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	p := q.RecordEmailAttemptParams{ID: id, Attempts: int32(job.Attempt), AttemptedAt: attemptedAt}
	var safe string
	switch {
	case sendErr == nil:
		p.Status = statusSent
	case job.Attempt >= maxAttempts:
		p.Status = statusFailed
	default:
		p.Status = statusRetrying
		next := w.retryAt(job)
		p.NextAttemptAt = &next
	}
	if sendErr != nil {
		safe = mail.SafeError(sendErr)
		if safe == "" {
			safe = "sending failed"
		}
		p.LastError = &safe
	}
	if p.Status != statusRetrying {
		end := s.opts.Now()
		p.FinishedAt = &end
	}
	n, err := s.q.RecordEmailAttempt(rctx, p)
	if err != nil {
		return fmt.Errorf("record email attempt: %w", err)
	}
	// SMTP replies may quote the recipient: logs and the job's error get the
	// text without local parts; the row keeps it whole for admins.
	redacted := redactAddresses(safe)
	switch {
	case n == 0 && sendErr == nil:
		// Canceled or deleted while the attempt ran, but it went out.
		log.Info("email sent", "attempt", job.Attempt, "canceled_meanwhile", true)
	case n == 0:
		// Canceled or deleted while the failed attempt ran.
	case p.Status == statusSent:
		log.Info("email sent", "attempt", job.Attempt)
	case p.Status == statusFailed:
		log.Warn("email failed", "attempt", job.Attempt, "final", true, "error", redacted)
	default:
		log.Warn("email failed", "attempt", job.Attempt, "retry_at", *p.NextAttemptAt, "error", redacted)
	}
	if sendErr == nil || n == 0 {
		return nil
	}
	return errors.New(redacted)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// NewClient builds the River client that works the email queue.
func NewClient(pool *pgxpool.Pool, w *Worker) (*river.Client[pgx.Tx], error) {
	ws := river.NewWorkers()
	if err := river.AddWorkerSafely(ws, w); err != nil {
		return nil, fmt.Errorf("add email worker: %w", err)
	}
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:               map[string]river.QueueConfig{QueueEmail: {MaxWorkers: workers}},
		Workers:              ws,
		RescueStuckJobsAfter: rescueAfter,
	})
	if err != nil {
		return nil, fmt.Errorf("river client: %w", err)
	}
	return c, nil
}
