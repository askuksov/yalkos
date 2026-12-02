package gitlink

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// errInterrupted is the reason of an event whose processing job is gone.
const errInterrupted = "processing was interrupted; process it again"

// RecoverInterrupted fails pending events that have no live job any more
// (the process stopped or crashed mid-run, River discarded the job), so they
// show in the log and can be processed again. Rows locked by a run in
// progress or a deletion are skipped and picked up by a later run. River's
// tables are unknown to sqlc, hence raw SQL.
func (s *Service) RecoverInterrupted(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE git_events e
		SET status = 'failed', error = $1, processed_at = $2
		WHERE e.status = 'pending' AND e.id IN (
		  SELECT x.id FROM git_events x
		  WHERE x.status = 'pending'
		    AND NOT EXISTS (
		      SELECT 1 FROM river_job j
		      WHERE j.kind = $3 AND j.args ->> 'eventId' = x.id::text
		        AND j.state IN ('available', 'pending', 'retryable', 'running', 'scheduled'))
		  FOR UPDATE SKIP LOCKED)`,
		errInterrupted, s.opts.Now(), KindApply)
	if err != nil {
		return 0, fmt.Errorf("recover interrupted git events: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Accepting reports whether a connection exists and is enabled, so the HTTP
// layer can refuse a request before reading its body.
func (s *Service) Accepting(ctx context.Context, connID uuid.UUID) (bool, error) {
	enabled, err := s.q.GitConnectionEnabled(ctx, connID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get git connection: %w", err)
	}
	return enabled, nil
}
