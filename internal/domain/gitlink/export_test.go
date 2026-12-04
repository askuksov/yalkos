package gitlink

import (
	"context"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/store/q"
)

// ApplyNow processes a received event the way the queue's worker does.
func (s *Service) ApplyNow(ctx context.Context, eventID uuid.UUID) error {
	return s.process(ctx, eventID)
}

// ApplyOnce applies a received event in one transaction and returns the raw
// error, which ApplyNow records on the event instead.
func (s *Service) ApplyOnce(ctx context.Context, eventID uuid.UUID) error {
	return s.inTx(ctx, func(tx *q.Queries) error { return s.apply(ctx, tx, eventID) })
}
