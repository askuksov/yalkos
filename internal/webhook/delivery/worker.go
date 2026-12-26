package delivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/jobs"
)

// DefaultDelays are the waits after the first, second and third failed attempt.
var DefaultDelays = []time.Duration{time.Minute, time.Hour, 6 * time.Hour}

const (
	workers = 10
	// jobTimeout bounds one River attempt; the send itself stops sooner.
	jobTimeout = 10 * time.Second
	// recordTimeout bounds recording an outcome; it runs detached from the
	// attempt's deadline.
	recordTimeout = 3 * time.Second
)

// Worker works delivery jobs: one send per job run.
type Worker struct {
	river.WorkerDefaults[webhook.DeliveryArgs]
	Service *webhook.Service
	Sender  webhook.Sender
	// Delays are the waits after failed attempts, indexed by the number of
	// failures so far; DefaultDelays when empty.
	Delays []time.Duration
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Timeout implements river.Worker.
func (*Worker) Timeout(*river.Job[webhook.DeliveryArgs]) time.Duration { return jobTimeout }

// retryAt is when a job that just failed is tried again: the wait after this
// many failures, counted from the start of the attempt. len(job.Errors) does
// not include the current failure yet. An attempt that outlasted its wait is
// tried again right away: River replaces a retry time already past with its
// own schedule, which waits up to minutes for the fourth attempt.
func (w *Worker) retryAt(job *river.Job[webhook.DeliveryArgs]) time.Time {
	delays := w.Delays
	if len(delays) == 0 {
		delays = DefaultDelays
	}
	now := time.Now()
	if w.Now != nil {
		now = w.Now()
	}
	from := now
	if job.AttemptedAt != nil {
		from = *job.AttemptedAt
	}
	at := from.Add(delays[min(len(job.Errors), len(delays)-1)])
	if at.Before(now) {
		return now
	}
	return at
}

// NextRetry implements river.Worker.
func (w *Worker) NextRetry(job *river.Job[webhook.DeliveryArgs]) time.Time { return w.retryAt(job) }

// Work makes one attempt. A deleted delivery ends the job quietly and a
// disabled webhook cancels it. The outcome is recorded before the job
// reports, even after the job timeout; a failed attempt returns an error so
// that River retries.
func (w *Worker) Work(ctx context.Context, job *river.Job[webhook.DeliveryArgs]) error {
	id := job.Args.DeliveryID
	a, err := w.Service.LoadAttempt(ctx, id)
	switch {
	case errors.Is(err, webhook.ErrGone):
		return nil
	case errors.Is(err, webhook.ErrDisabled):
		return river.JobCancel(err)
	case err != nil:
		return fmt.Errorf("load attempt: %w", err)
	}
	res := w.Sender.Send(ctx, a)
	// A stopped client cancels the context: the attempt is not counted, River
	// puts the job back.
	if cerr := ctx.Err(); cerr != nil && !errors.Is(cerr, context.DeadlineExceeded) {
		return cerr
	}
	// The job's context may already be past its deadline; the outcome is still
	// recorded so that the delivery matches what River counts. A stop returned
	// above.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	next := w.retryAt(job)
	if err := w.Service.Record(rctx, id, res, job.Attempt, &next); errors.Is(err, webhook.ErrGone) {
		return nil
	} else if err != nil {
		return fmt.Errorf("record attempt: %w", err)
	}
	if res.OK() {
		return nil
	}
	// River stores the error as JSON, which cannot hold a NUL byte: one bad
	// entry would stop its whole batch of completions. Whatever the sender
	// gave, only clean, bounded text goes back.
	return errors.New(webhook.CleanText(res.Err, webhook.MaxErrorChars))
}

// Register adds the delivery worker and queue to the shared job client.
func Register(s *jobs.Set, w *Worker) error {
	if err := jobs.Add(s, w); err != nil {
		return fmt.Errorf("add delivery worker: %w", err)
	}
	s.Work(webhook.QueueDeliveries, workers)
	return nil
}
