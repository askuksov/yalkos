package app

import (
	"context"
	"testing"
	"time"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
)

// TestJobClientRescuesEveryKind: a job of any kind left running by a killed
// process is rescued for a retry, not discarded, by the one client that
// leads. A kind no worker knows is discarded, which shows the check can fail.
func TestJobClientRescuesEveryKind(t *testing.T) {
	_, pool := testdb.New(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{
		webhook.KindDelivery:       webhook.QueueDeliveries,
		notification.KindBatch:     notification.QueueNotifications,
		notification.KindChannel:   notification.QueueNotifications,
		gitlink.KindApply:          gitlink.QueueGit,
		email.KindSend:             email.QueueEmail,
		"kind_without_worker_test": "nobody",
	}
	// The next retry of a rescued job is hours away, so no worker runs it
	// (the workers have no services here): River's default retry policy counts
	// recorded errors, not attempts, so each job carries nine earlier errors
	// and its tenth retry waits 10^4 s; the delivery and email workers, which
	// pick their own retry time, wait a day. Without the errors the default
	// retry came after about a second and the scheduler made the job available
	// again before the check. An hour since the attempt is past every worker's
	// timeout and the rescue threshold.
	for kind, queue := range kinds {
		if _, err := pool.Exec(ctx, `INSERT INTO river_job (args, attempt, attempted_at, attempted_by, errors, kind,
			max_attempts, queue, state) VALUES ('{}', 10, now() - interval '1 hour', ARRAY['killed-client'],
			array_fill(jsonb_build_object('at', now() - interval '2 hours', 'attempt', 1, 'error', 'earlier failure', 'trace', ''), ARRAY[9]),
			$1, 25, $2, 'running')`,
			kind, queue); err != nil {
			t.Fatal(err)
		}
	}
	// Email is off: its jobs must still be rescued.
	c, err := newJobClient(pool, jobWorkers{
		delivery: &delivery.Worker{Delays: []time.Duration{24 * time.Hour}},
		batch:    &notification.BatchWorker{},
		channel:  &notification.ChannelWorker{},
		git:      &gitlink.Worker{},
		email:    &email.Worker{Delays: []time.Duration{24 * time.Hour}},
	}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := c.StopAndCancel(sctx); err != nil {
			t.Errorf("stop client: %v", err)
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for {
		var running int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE state = 'running'`).Scan(&running); err != nil {
			t.Fatal(err)
		}
		if running == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d jobs still running after 30 s", running)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for kind := range kinds {
		var state, lastError string
		if err := pool.QueryRow(ctx, `SELECT state::text, errors[array_length(errors, 1)] ->> 'error' FROM river_job
			WHERE kind = $1`, kind).Scan(&state, &lastError); err != nil {
			t.Fatal(err)
		}
		want := "retryable"
		if kind == "kind_without_worker_test" {
			want = "discarded"
		}
		if state != want || lastError != "Stuck job rescued by JobRescuer" {
			t.Errorf("%s job = %s (%q), want %s by the rescuer", kind, state, lastError, want)
		}
	}
}
