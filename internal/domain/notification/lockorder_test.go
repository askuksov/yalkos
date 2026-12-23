package notification_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/store/q"
)

// TestNotificationUpdatesLockInIdOrder: reading all and marking dispatched
// lock a person's rows lowest id first, whatever order the rows are stored
// in, so that the two never wait on each other in a cycle.
func TestNotificationUpdatesLockInIdOrder(t *testing.T) {
	for name, update := range map[string]func(ctx context.Context, db *q.Queries, user uuid.UUID, ids []uuid.UUID) error{
		"read all": func(ctx context.Context, db *q.Queries, user uuid.UUID, _ []uuid.UUID) error {
			now := time.Now()
			return db.MarkAllNotificationsRead(ctx, q.MarkAllNotificationsReadParams{Now: &now, UserID: user, HiddenKinds: []string{}})
		},
		"dispatched": func(ctx context.Context, db *q.Queries, _ uuid.UUID, ids []uuid.UUID) error {
			now := time.Now()
			return db.MarkNotificationsDispatched(ctx, q.MarkNotificationsDispatchedParams{Now: &now, Ids: ids})
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, notification.Options{})
			ctx := context.Background()
			is := e.create(ctx, t, e.a, issue.CreateInput{Title: "t"})
			ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
			slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
			// Stored highest id first.
			for i := len(ids) - 1; i >= 0; i-- {
				if _, err := e.pool.Exec(ctx, `INSERT INTO notifications (id, user_id, issue_id, kind, actor_id, via, data, created_at)
					VALUES ($1, $2, $3, 'assigned', $4, 'web', '{}', now())`, ids[i], e.b.ID, is.ID, e.a.ID); err != nil {
					t.Fatal(err)
				}
			}
			// Another transaction holds the middle row.
			hold, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = hold.Rollback(ctx) }()
			if _, err := hold.Exec(ctx, `SELECT 1 FROM notifications WHERE id = $1 FOR UPDATE`, ids[1]); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- update(ctx, q.New(e.pool), e.b.ID, ids) }()
			eventually(t, "the update to wait for the held row", func() bool {
				var n int
				err := e.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n)
				return err == nil && n > 0
			})
			// The update holds the lower id and has not touched the higher one.
			try := func(id uuid.UUID) error {
				return pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `SELECT 1 FROM notifications WHERE id = $1 FOR UPDATE NOWAIT`, id)
					return err
				})
			}
			if err := try(ids[2]); err != nil {
				t.Errorf("the highest id is locked before the held one: %v", err)
			}
			if err := try(ids[0]); err == nil {
				t.Error("the lowest id is not locked before the held one")
			} else if !isLockNotAvailable(err) {
				t.Fatal(err)
			}
			if err := hold.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the update did not finish")
			}
		})
	}
}

func isLockNotAvailable(err error) bool {
	var pe interface{ SQLState() string }
	return errors.As(err, &pe) && pe.SQLState() == "55P03"
}
