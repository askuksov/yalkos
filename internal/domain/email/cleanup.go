package email

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/askuksov/yalkos/internal/store/q"
)

// retention is how long a finished message is kept, unless its invite is
// still active.
const retention = 30 * 24 * time.Hour

// errInterrupted is the error of a waiting message whose job is gone.
const errInterrupted = "sending was interrupted"

// Cleanup deletes messages finished more than 30 days before now, except
// those of an invite that is still active.
func (s *Service) Cleanup(ctx context.Context, now time.Time) (int64, error) {
	n, err := s.q.DeleteOldEmails(ctx, q.DeleteOldEmailsParams{Cutoff: now.Add(-retention), Now: now})
	if err != nil {
		return 0, fmt.Errorf("delete old email messages: %w", err)
	}
	return n, nil
}

// RecoverInterrupted fails waiting messages that have no live job any more
// (River discarded or lost it), so they show as failed instead of sending
// forever. Rows locked by an attempt being recorded are skipped and picked up
// by a later run. River's tables are unknown to sqlc, hence raw SQL.
func (s *Service) RecoverInterrupted(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE email_messages m
		SET status = 'failed', last_error = $1, body_text = NULL, body_html = NULL,
		    next_attempt_at = NULL, finished_at = $2
		WHERE m.status IN ('pending', 'retrying') AND m.id IN (
		  SELECT x.id FROM email_messages x
		  WHERE x.status IN ('pending', 'retrying')
		    AND NOT EXISTS (
		      SELECT 1 FROM river_job j
		      WHERE j.kind = $3 AND j.args ->> 'messageId' = x.id::text
		        AND j.state IN ('available', 'pending', 'retryable', 'running', 'scheduled'))
		  FOR UPDATE SKIP LOCKED)`,
		errInterrupted, s.opts.Now(), KindSend)
	if err != nil {
		return 0, fmt.Errorf("recover interrupted email messages: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ReasonNotConfigured is the error of messages failed because email is off.
const ReasonNotConfigured = "email is not configured"

// FailUnsendable fails every waiting message with reason, for a start with
// email off: nothing would send them, and their invites would show the email
// as sending forever. If email is turned on later, their old jobs find the
// messages finished and end without sending.
func (s *Service) FailUnsendable(ctx context.Context, reason string) (int64, error) {
	n, err := s.q.FailWaitingEmails(ctx, q.FailWaitingEmailsParams{Reason: &reason, Now: s.opts.Now()})
	if err != nil {
		return 0, fmt.Errorf("fail waiting email messages: %w", err)
	}
	return n, nil
}

// RunCleanup fails interrupted messages and deletes old ones now and then
// every interval until ctx ends.
func (s *Service) RunCleanup(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.RecoverInterrupted(ctx); err != nil && ctx.Err() == nil {
			logger.Error("email recovery failed", "error", err)
		} else if n > 0 {
			logger.Warn("interrupted email messages failed", "count", n)
		}
		if n, err := s.Cleanup(ctx, s.opts.Now()); err != nil && ctx.Err() == nil {
			logger.Error("email cleanup failed", "error", err)
		} else if n > 0 {
			logger.Info("email messages cleaned up", "deleted", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
