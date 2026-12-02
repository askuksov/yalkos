package gitlink

import (
	"context"

	"github.com/google/uuid"
)

// ApplyNow processes a received event the way the queue's worker does.
func (s *Service) ApplyNow(ctx context.Context, eventID uuid.UUID) error {
	return s.process(ctx, eventID)
}
