// Package jobs builds the River client that works every background queue.
//
// River elects one leader per database, and only the leader rescues jobs left
// running by a killed process. A rescued job whose kind the leader has no
// worker for is discarded instead of retried, so one client knows every kind:
// each queue's package adds its workers to a Set, and the Set builds the
// client.
package jobs

import (
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// RescueAfter is how long a job may stay running before River's rescuer
// takes it back. Every worker's timeout is below it (the longest is one
// minute), so a job running longer was stranded by a killed process. River's
// default (1 h) would leave its work waiting for hours; River also requires a
// value above the client's job timeout (1 min by default).
const RescueAfter = 2 * time.Minute

// Set collects the workers of every job kind and the queues to work.
type Set struct {
	workers *river.Workers
	queues  map[string]river.QueueConfig
}

// New returns an empty Set.
func New() *Set {
	return &Set{workers: river.NewWorkers(), queues: map[string]river.QueueConfig{}}
}

// Add registers the worker of one job kind.
func Add[T river.JobArgs](s *Set, w river.Worker[T]) error {
	return river.AddWorkerSafely(s.workers, w)
}

// Work makes the client work queue with up to maxWorkers jobs at a time.
func (s *Set) Work(queue string, maxWorkers int) {
	s.queues[queue] = river.QueueConfig{MaxWorkers: maxWorkers}
}

// Client builds the River client. With testOnly the client skips start-up
// delays that tests do not want.
func (s *Set) Client(pool *pgxpool.Pool, testOnly bool) (*river.Client[pgx.Tx], error) {
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:               s.queues,
		Workers:              s.workers,
		RescueStuckJobsAfter: RescueAfter,
		TestOnly:             testOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("river client: %w", err)
	}
	return c, nil
}
