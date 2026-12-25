package notification

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	// QuietWindow is how long a person's notifications must rest before
	// their batch is sent: a burst of changes gives one message.
	QuietWindow = 2 * time.Minute
	// MaxWindow is the longest the oldest notification of a batch waits for
	// the quiet.
	MaxWindow = 10 * time.Minute
	// strandedAfter is the age of an undispatched notification without a
	// batch after which RecoverStrandedBatches starts one.
	strandedAfter = 15 * time.Minute
	// scheduleLockSpace is the first key of the advisory locks between the
	// changes that ask for a person's batch and the end of that batch. The
	// two-key locks never meet the one-key ones.
	scheduleLockSpace = 0x6e626174 // "nbat"
)

// errNoQueue reports a batch asked for before the queue is set: a wiring
// mistake.
var errNoQueue = errors.New("notification queue is not set")

var _ BatchScheduler = (*Service)(nil)

// Schedule implements BatchScheduler: it queues the person's batch, due
// after the quiet window, in the caller's transaction. While a batch of the
// person is waiting or running, River inserts no second one; the shared lock
// held until the caller commits keeps a running batch from ending before it
// sees the caller's notifications.
func (s *Service) Schedule(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if s.queue == nil {
		return errNoQueue
	}
	if err := s.q.WithTx(tx).ShareNotificationSchedule(ctx, q.ShareNotificationScheduleParams{
		Space: scheduleLockSpace, UserID: userID.String(),
	}); err != nil {
		return fmt.Errorf("lock notification schedule: %w", err)
	}
	at := s.opts.Now().Add(QuietWindow)
	if _, err := s.queue.InsertTx(ctx, tx, BatchArgs{UserID: userID}, &river.InsertOpts{ScheduledAt: at}); err != nil {
		return fmt.Errorf("queue notification batch: %w", err)
	}
	return nil
}

// wait is how long a batch still waits: until its newest notification has
// rested for the quiet window, but no longer than the max window after its
// oldest. Zero means send now.
func wait(oldest, newest, now time.Time) time.Duration {
	if !newest.After(now.Add(-QuietWindow)) || !oldest.After(now.Add(-MaxWindow)) {
		return 0
	}
	until := newest.Add(QuietWindow)
	if limit := oldest.Add(MaxWindow); limit.Before(until) {
		until = limit
	}
	return until.Sub(now)
}

// runBatch hands the person's undispatched notifications to email and their
// channels in one transaction, and marks them all dispatched in it. It
// snoozes the job while the notifications are not quiet yet; endBatch then
// decides whether the job is done.
func (s *Service) runBatch(ctx context.Context, job *river.Job[BatchArgs]) error {
	// Jobs act for the workspace; each recipient is checked on its own.
	ctx = access.WithViewer(ctx, access.System)
	user := job.Args.UserID
	var snooze time.Duration
	err := kit.InTxWith(ctx, s.pool, s.q, func(tx pgx.Tx, db *q.Queries) error {
		snooze = 0
		if err := db.LockNotificationBatch(ctx, user.String()); err != nil {
			return fmt.Errorf("lock notification batch: %w", err)
		}
		rows, err := db.UndispatchedNotifications(ctx, user)
		if err != nil {
			return fmt.Errorf("undispatched notifications: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		now := s.opts.Now()
		if snooze = wait(rows[0].CreatedAt, rows[len(rows)-1].CreatedAt, now); snooze > 0 {
			return nil
		}
		if s.afterLoad != nil {
			s.afterLoad()
		}
		if err := s.dispatch(ctx, tx, db, user, rows); err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		if err := db.MarkNotificationsDispatched(ctx, q.MarkNotificationsDispatchedParams{Now: &now, Ids: ids}); err != nil {
			return fmt.Errorf("mark notifications dispatched: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if snooze > 0 {
		return river.JobSnooze(snooze)
	}
	return s.endBatch(ctx, job)
}

// endBatch completes the job, in a transaction that makes sure nothing is
// left for it. Every loaded notification is dispatched now: one left, or a
// change that asked for the batch and has not committed, came while the
// batch ran, when River would not insert another batch; the job snoozes and
// sends it next. The exclusive lock is only tried, so that a batch never
// waits in line in front of the changes. Completing the job in the
// transaction that holds the lock means a change that asks after it commits
// finds no live batch and inserts its own.
func (s *Service) endBatch(ctx context.Context, job *river.Job[BatchArgs]) error {
	user := job.Args.UserID
	again := false
	err := kit.InTxWith(ctx, s.pool, s.q, func(tx pgx.Tx, db *q.Queries) error {
		locked, err := db.TryLockNotificationSchedule(ctx, q.TryLockNotificationScheduleParams{
			Space: scheduleLockSpace, UserID: user.String(),
		})
		if err != nil {
			return fmt.Errorf("lock notification schedule: %w", err)
		}
		if again = !locked; again {
			return nil
		}
		if again, err = db.HasUndispatchedNotifications(ctx, user); err != nil || again {
			return err
		}
		if err := s.completeJob(ctx, tx, job); err != nil {
			return fmt.Errorf("complete notification batch: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if again {
		return river.JobSnooze(QuietWindow)
	}
	return nil
}

// RecoverStrandedBatches queues a batch for every person who has
// notifications waiting longer than they should with no batch to send them
// (a lost or discarded job). River's tables are unknown to sqlc, hence raw
// SQL.
func (s *Service) RecoverStrandedBatches(ctx context.Context) error {
	if s.queue == nil {
		return errNoQueue
	}
	now := s.opts.Now()
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT n.user_id FROM notifications n
		WHERE n.dispatched_at IS NULL AND n.created_at < $1
		  AND NOT EXISTS (
		    SELECT 1 FROM river_job j
		    WHERE j.kind = $2 AND j.args ->> 'userId' = n.user_id::text
		      AND j.state IN ('available', 'pending', 'retryable', 'running', 'scheduled'))`,
		now.Add(-strandedAfter), KindBatch)
	if err != nil {
		return fmt.Errorf("stranded notifications: %w", err)
	}
	users, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("stranded notifications: %w", err)
	}
	for _, u := range users {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			_, err := s.queue.InsertTx(ctx, tx, BatchArgs{UserID: u}, &river.InsertOpts{ScheduledAt: now})
			return err
		})
		if err != nil {
			return fmt.Errorf("queue stranded notification batch: %w", err)
		}
	}
	return nil
}
