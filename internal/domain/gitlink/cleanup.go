package gitlink

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// eventRetention is how long the event log keeps a finished event.
const eventRetention = 7 * 24 * time.Hour

// Cleanup deletes finished events received more than seven days before now.
func (s *Service) Cleanup(ctx context.Context, now time.Time) (int64, error) {
	n, err := s.q.DeleteOldGitEvents(ctx, now.Add(-eventRetention))
	if err != nil {
		return 0, fmt.Errorf("delete old git events: %w", err)
	}
	return n, nil
}

// RunCleanup fails interrupted events and deletes old ones now and then every
// interval until ctx ends.
func (s *Service) RunCleanup(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.RecoverInterrupted(ctx); err != nil && ctx.Err() == nil {
			logger.Error("git event recovery failed", "error", err)
		} else if n > 0 {
			logger.Warn("interrupted git events failed", "count", n)
		}
		if n, err := s.Cleanup(ctx, s.opts.Now()); err != nil && ctx.Err() == nil {
			logger.Error("git event cleanup failed", "error", err)
		} else if n > 0 {
			logger.Info("git events cleaned up", "deleted", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Reprocess queues a failed event again.
func (s *Service) Reprocess(ctx context.Context, actor account.User, eventID uuid.UUID) error {
	if err := authorize(actor); err != nil {
		return err
	}
	return kit.InTxWith(ctx, s.pool, s.q, func(tx pgx.Tx, db *q.Queries) error {
		n, err := db.RequeueGitEvent(ctx, eventID)
		if err != nil {
			return fmt.Errorf("requeue git event: %w", err)
		}
		if n == 0 {
			if _, err := db.GetGitEventStatus(ctx, eventID); errors.Is(err, pgx.ErrNoRows) {
				return kit.NotFoundError{Entity: "GitEvent"}
			} else if err != nil {
				return fmt.Errorf("get git event: %w", err)
			}
			return kit.Input("id", kit.ReasonNotAllowed, "only a failed event can be processed again")
		}
		if _, err := s.opts.Queue.InsertTx(ctx, tx, ApplyArgs{EventID: eventID}, nil); err != nil {
			return fmt.Errorf("queue git event: %w", err)
		}
		return nil
	})
}
