package notification

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
)

// SetAfterLoad makes batches call f after they load the notifications and
// before they commit.
func SetAfterLoad(s *Service, f func()) { s.afterLoad = f }

// SetCompleteJob replaces how a finished batch completes its job in its
// transaction; River's own way works only inside its workers.
func SetCompleteJob(s *Service, f func(ctx context.Context, tx pgx.Tx, jobID int64) error) {
	s.completeJob = func(ctx context.Context, tx pgx.Tx, job *river.Job[BatchArgs]) error { return f(ctx, tx, job.ID) }
}

// SetAfterDueList makes CheckDue call f after it lists the issues due and
// before it handles them.
func SetAfterDueList(s *Service, f func()) { s.afterDueList = f }
