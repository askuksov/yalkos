package notification_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/testfx"
)

func TestCleanupRemovesOldRead(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	e := newEnv(t, notification.Options{})
	svc := notification.New(e.pool, notification.Options{Now: testfx.Clock(now)})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	insert := func(readAgo, createdAgo time.Duration) uuid.UUID {
		var readAt *time.Time
		if readAgo > 0 {
			r := now.Add(-readAgo)
			readAt = &r
		}
		var id uuid.UUID
		if err := e.pool.QueryRow(ctx, `INSERT INTO notifications (user_id, issue_id, kind, data, created_at, read_at)
			VALUES ($1, $2, 'assigned', '{}', $3, $4) RETURNING id`, e.b.ID, is.ID, now.Add(-createdAgo), readAt).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	day := 24 * time.Hour
	old := insert(91*day, 100*day)
	recent := insert(89*day, 100*day)
	unread := insert(0, 200*day)

	hash := func(b byte) []byte { return []byte{b} }
	for _, c := range []struct {
		hash []byte
		at   time.Time
	}{{hash(1), now.Add(-time.Minute)}, {hash(2), now.Add(time.Minute)}} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO telegram_link_codes (code_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
			c.hash, e.b.ID, c.at); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := svc.Cleanup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("removed %d notifications, want 1", removed)
	}
	var left []uuid.UUID
	rows, err := e.pool.Query(ctx, `SELECT id FROM notifications WHERE kind = 'assigned' AND user_id = $1`, e.b.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	rows.Close()
	has := func(id uuid.UUID) bool {
		for _, l := range left {
			if l == id {
				return true
			}
		}
		return false
	}
	if has(old) || !has(recent) || !has(unread) {
		t.Errorf("notifications left = %v, want the 89-day-old read one and the unread one, not the 91-day-old read one", left)
	}
	var codes int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM telegram_link_codes`).Scan(&codes); err != nil {
		t.Fatal(err)
	}
	if codes != 1 {
		t.Errorf("%d link codes left, want the unexpired one", codes)
	}
}
