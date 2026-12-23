package notification

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// readKept is how long a read notification is kept.
const readKept = 90 * 24 * time.Hour

// Cleanup removes the notifications read more than 90 days ago and the
// expired Telegram link codes, and returns how many notifications went.
func (s *Service) Cleanup(ctx context.Context) (int64, error) {
	now := s.opts.Now()
	before := now.Add(-readKept)
	removed, err := s.q.DeleteOldReadNotifications(ctx, &before)
	if err != nil {
		return 0, fmt.Errorf("delete old read notifications: %w", err)
	}
	if _, err := s.q.DeleteExpiredLinkCodes(ctx, now); err != nil {
		return removed, fmt.Errorf("delete expired link codes: %w", err)
	}
	return removed, nil
}

// RunCleanup calls Cleanup at once and then every interval until ctx is
// done; it logs the error, if any, and the count when something was removed.
func (s *Service) RunCleanup(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		n, err := s.Cleanup(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Error("notification cleanup failed", slog.String("error", err.Error()))
		}
		if n > 0 {
			logger.Info("notification cleanup", slog.Int64("removed", n))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
