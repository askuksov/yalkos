package gitlink

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/internal/jobs"
)

const (
	// KindApply is the River job kind that processes a received event.
	KindApply = "git_event"
	// QueueGit is the River queue of received git events. One worker keeps
	// the events of a repository in the order they arrived.
	QueueGit = "git"

	applyTimeout = 30 * time.Second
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

// Register adds the git worker and queue to the shared job client. One
// worker keeps the events of a repository in the order they arrived.
func Register(s *jobs.Set, w *Worker) error {
	if err := jobs.Add(s, w); err != nil {
		return fmt.Errorf("add git worker: %w", err)
	}
	s.Work(QueueGit, 1)
	return nil
}
