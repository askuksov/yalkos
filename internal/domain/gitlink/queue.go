package gitlink

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

const (
	// KindApply is the River job kind that processes a received event.
	KindApply = "git_event"
	// QueueGit is the River queue of received git events. One worker keeps
	// the events of a repository in the order they arrived.
	QueueGit = "git"

	applyTimeout = 30 * time.Second
	// rescueAfter must be above the job timeout (River requires it).
	rescueAfter = 2 * time.Minute
)

// ApplyArgs are the arguments of a processing job.
type ApplyArgs struct {
	EventID uuid.UUID `json:"eventId"`
}

// Kind implements river.JobArgs.
func (ApplyArgs) Kind() string { return KindApply }

// InsertOpts implements river.JobArgsWithInsertOpts: one attempt, a failed
// event waits for Reprocess.
func (ApplyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueGit, MaxAttempts: 1}
}

// Worker processes received events.
type Worker struct {
	river.WorkerDefaults[ApplyArgs]
	Service *Service
}

// Timeout implements river.Worker.
func (*Worker) Timeout(*river.Job[ApplyArgs]) time.Duration { return applyTimeout }

// Work processes one event. An event that fails is marked failed and the job
// ends without error, so River does not retry it.
func (w *Worker) Work(ctx context.Context, job *river.Job[ApplyArgs]) error {
	return w.Service.process(ctx, job.Args.EventID)
}

// NewClient builds the River client that works the git queue.
func NewClient(pool *pgxpool.Pool, w *Worker) (*river.Client[pgx.Tx], error) {
	ws := river.NewWorkers()
	if err := river.AddWorkerSafely(ws, w); err != nil {
		return nil, fmt.Errorf("add git worker: %w", err)
	}
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:               map[string]river.QueueConfig{QueueGit: {MaxWorkers: 1}},
		Workers:              ws,
		RescueStuckJobsAfter: rescueAfter,
	})
	if err != nil {
		return nil, fmt.Errorf("river client: %w", err)
	}
	return c, nil
}
