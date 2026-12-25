package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Channel is the PostgreSQL notification channel events are sent on.
const Channel = "yalkos_live"

// Publisher sends an event in the transaction db is bound to. PostgreSQL
// delivers it when that transaction commits and drops it when it rolls back
// or starts over, so listeners never see a change that did not happen.
type Publisher interface {
	Publish(ctx context.Context, db *q.Queries, e Event) error
}

// Notifier is the Publisher that uses pg_notify.
type Notifier struct {
	now func() time.Time
}

var _ Publisher = (*Notifier)(nil)
var _ event.Emitter = (*Notifier)(nil)

// NewPublisher creates a Notifier that stamps events with now.
func NewPublisher(now func() time.Time) *Notifier { return &Notifier{now: now} }

// Publish fills Via and Client from the origin in ctx when e has no Via, sets
// the time and sends e.
func (n *Notifier) Publish(ctx context.Context, db *q.Queries, e Event) error {
	if e.Via == "" {
		o := OriginFrom(ctx)
		e.Via, e.Client = o.Via, o.Client
	}
	e.At = n.now()
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("live: encode event: %w", err)
	}
	if err := db.LiveNotify(ctx, string(b)); err != nil {
		return fmt.Errorf("live: notify: %w", err)
	}
	return nil
}

// Emit implements event.Emitter: every change is published as a live event.
func (n *Notifier) Emit(ctx context.Context, tx pgx.Tx, c event.Change) error {
	db := q.New(tx)
	e := Event{
		Kind: Kind(c.Resource), Action: string(c.Action), ID: c.EntityID, ProjectIDs: c.ProjectIDs,
	}
	if c.ActorID != uuid.Nil {
		e.ActorID = &c.ActorID
	}
	if c.Resource == event.Comment {
		id, err := db.LiveCommentIssue(ctx, c.EntityID)
		switch {
		case err == nil:
			e.IssueID = &id
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("live: comment issue: %w", err)
		}
	}
	return n.Publish(ctx, db, e)
}

// Reset publishes an event that tells clients to reload everything.
func Reset(ctx context.Context, db *q.Queries) error {
	return NewPublisher(time.Now).Publish(ctx, db, Event{Kind: KindReset})
}

// Access publishes an event that tells the hub who can see which project may
// have changed. Send it in the transaction of the change, before the events
// that the new rule must already apply to, and after those of a project that
// goes away with it.
func Access(ctx context.Context, db *q.Queries) error {
	return NewPublisher(time.Now).Publish(ctx, db, Event{Kind: KindAccess})
}

// FanOut is an event.Emitter that hands every change to each emitter in order.
type FanOut []event.Emitter

// Emit calls every emitter and returns the first error, skipping the rest.
func (f FanOut) Emit(ctx context.Context, tx pgx.Tx, c event.Change) error {
	for _, e := range f {
		if err := e.Emit(ctx, tx, c); err != nil {
			return err
		}
	}
	return nil
}
