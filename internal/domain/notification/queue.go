package notification

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/notify"
	"github.com/askuksov/yalkos/internal/notify/channel"
)

const (
	// QueueNotifications is the River queue of batches and channel sends.
	QueueNotifications = "notifications"
	// KindBatch is the River job kind that hands one person's notifications
	// to email and channels.
	KindBatch = "notification_batch"
	// KindChannel is the River job kind that sends one message to a channel.
	KindChannel = "notification_channel"

	// batchAttempts bounds the failed runs of a batch. Waiting for quiet
	// snoozes the job, which River does not count as an attempt.
	batchAttempts = 10
	// channelAttempts counts the first send and the retries.
	channelAttempts = 5
	workers         = 4
	batchTimeout    = time.Minute
	// channelTimeout leaves room past the send's own limit for recording
	// the outcome.
	channelTimeout = channel.Timeout + 20*time.Second
	// rescueAfter is how long a job may stay running before River's rescuer
	// takes it back; River requires it above the job timeouts.
	rescueAfter = 5 * time.Minute
)

// liveStates are the job states in which a batch still runs or will run: a
// second batch of the same person is not inserted then. River requires
// pending, scheduled, available and running among them.
var liveStates = []rivertype.JobState{
	rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
	rivertype.JobStateRunning, rivertype.JobStateScheduled,
}

// Inserter queues River jobs in a caller's transaction; *river.Client[pgx.Tx]
// implements it.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// BatchArgs are the arguments of a person's batch.
type BatchArgs struct {
	UserID uuid.UUID `json:"userId"`
}

// Kind implements river.JobArgs.
func (BatchArgs) Kind() string { return KindBatch }

// InsertOpts implements river.JobArgsWithInsertOpts: one live batch per person.
func (BatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: QueueNotifications, MaxAttempts: batchAttempts,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: liveStates},
	}
}

// ChannelArgs are the arguments of one send to a channel: the message is
// fixed when the batch runs.
type ChannelArgs struct {
	ChannelID uuid.UUID     `json:"channelId"`
	Digest    notify.Digest `json:"digest"`
}

// Kind implements river.JobArgs.
func (ChannelArgs) Kind() string { return KindChannel }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ChannelArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueNotifications, MaxAttempts: channelAttempts}
}

// BatchWorker runs batches.
type BatchWorker struct {
	river.WorkerDefaults[BatchArgs]
	Service *Service
}

// Timeout implements river.Worker.
func (*BatchWorker) Timeout(*river.Job[BatchArgs]) time.Duration { return batchTimeout }

// Work runs one person's batch.
func (w *BatchWorker) Work(ctx context.Context, job *river.Job[BatchArgs]) error {
	return w.Service.runBatch(ctx, job)
}

// ChannelWorker sends messages to channels.
type ChannelWorker struct {
	river.WorkerDefaults[ChannelArgs]
	Service *Service
}

// Timeout implements river.Worker.
func (*ChannelWorker) Timeout(*river.Job[ChannelArgs]) time.Duration { return channelTimeout }

// Work makes one attempt to send.
func (w *ChannelWorker) Work(ctx context.Context, job *river.Job[ChannelArgs]) error {
	return w.Service.sendToChannel(ctx, job.Args.ChannelID, job.Args.Digest)
}

// NewClient builds the River client that works the notifications queue.
func NewClient(pool *pgxpool.Pool, b *BatchWorker, c *ChannelWorker) (*river.Client[pgx.Tx], error) {
	ws := river.NewWorkers()
	if err := river.AddWorkerSafely(ws, b); err != nil {
		return nil, fmt.Errorf("add batch worker: %w", err)
	}
	if err := river.AddWorkerSafely(ws, c); err != nil {
		return nil, fmt.Errorf("add channel worker: %w", err)
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:               map[string]river.QueueConfig{QueueNotifications: {MaxWorkers: workers}},
		Workers:              ws,
		RescueStuckJobsAfter: rescueAfter,
	})
	if err != nil {
		return nil, fmt.Errorf("river client: %w", err)
	}
	return client, nil
}
