package notification_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/jobs"
	chn "github.com/askuksov/yalkos/internal/notify/channel"
)

// riverLag is how far the batch clock runs behind the real one: a batch is
// queued for its clock plus the quiet window, which is already past for
// River, and a notification made a quiet window before its clock is quiet.
const riverLag = 3 * time.Minute

// TestBatchCompletesInRealRiver runs batches in a started River client, the
// one the server builds: a finished batch completes its own job in its last
// transaction, and a later change gets a new batch.
func TestBatchCompletesInRealRiver(t *testing.T) {
	e := channelEnv(t)
	ctx := context.Background()
	clock := func() time.Time { return time.Now().Add(-riverLag) }
	svc := notification.New(e.pool, notification.Options{
		Now: clock, Channels: chn.NewSender(chn.Options{AllowPrivate: true}), AllowPrivate: true, BaseURL: batchBase,
	})
	set := jobs.New()
	if err := notification.Register(set, &notification.BatchWorker{Service: svc}, &notification.ChannelWorker{Service: svc}); err != nil {
		t.Fatal(err)
	}
	client, err := set.Client(e.pool, false)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetQueue(client)
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := client.StopAndCancel(sctx); err != nil {
			t.Errorf("stop client: %v", err)
		}
	})

	r := newReceiver(t)
	if _, _, err := svc.CreateChannel(ctx, e.b.ID, notification.ChannelInput{Kind: chn.KindWebhook, URL: r.URL + "/in"}); err != nil {
		t.Fatal(err)
	}
	is := e.create(ctx, t, e.a, issue.CreateInput{Title: "Notify people"})
	// add stores a notification already quiet and asks for a batch, as the
	// emitter does.
	add := func() {
		t.Helper()
		err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO notifications (user_id, issue_id, kind, actor_id, via, data, created_at)
				VALUES ($1, $2, 'assigned', $3, 'web', '{}', $4)`, e.b.ID, is.ID, e.a.ID, clock().Add(-notification.QuietWindow)); err != nil {
				return err
			}
			return svc.Schedule(ctx, tx, e.b.ID)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	type job struct {
		id     int64
		state  string
		errors int
	}
	jobs := func() []job {
		t.Helper()
		rows, err := e.pool.Query(ctx, `SELECT id, state::text, coalesce(array_length(errors, 1), 0) FROM river_job
			WHERE kind = $1 AND args ->> 'userId' = $2 ORDER BY id`, notification.KindBatch, e.b.ID.String())
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (job, error) {
			var j job
			err := r.Scan(&j.id, &j.state, &j.errors)
			return j, err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	received := func() int {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.got)
	}
	// waitDone waits until n batches exist and all completed without an
	// error, and n messages reached the channel.
	waitDone := func(n int) []job {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			js := jobs()
			done := len(js) == n && received() == n
			for _, j := range js {
				done = done && j.state == "completed" && j.errors == 0
			}
			if done {
				return js
			}
			if time.Now().After(deadline) {
				t.Fatalf("batches = %+v, %d messages received; want %d completed without errors", js, received(), n)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	add()
	first := waitDone(1)
	if n := undispatchedOf(t, e, e.b.ID.String()); n != 0 {
		t.Fatalf("%d notifications left undispatched", n)
	}

	// A later change finds no live batch and gets its own.
	add()
	second := waitDone(2)
	if second[0].id != first[0].id || second[1].id == first[0].id {
		t.Fatalf("batches = %+v, want the first and a new one", second)
	}
}

func undispatchedOf(t *testing.T, e env, user string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications
		WHERE user_id = $1 AND dispatched_at IS NULL`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
