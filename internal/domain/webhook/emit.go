package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/store/q"
)

// dateTimeLayout is the payload date-time format: UTC, milliseconds, truncated.
const dateTimeLayout = "2006-01-02T15:04:05.000Z"

// Built is a payload built for one change. UpdatedFrom nil means the key is
// absent; URL nil is stored as JSON null.
type Built struct {
	Type                     string
	Data, UpdatedFrom, Actor json.RawMessage
	URL                      *string
}

// Builder builds payload parts from the database inside the change's transaction.
type Builder interface {
	Build(ctx context.Context, db *q.Queries, c event.Change) (Built, error)
	Actor(ctx context.Context, db *q.Queries, userID uuid.UUID) (json.RawMessage, error)
}

// Inserter queues River jobs in a caller's transaction; *river.Client[pgx.Tx]
// satisfies it.
type Inserter interface {
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// envelope is the stored payload; webhookTimestamp is added per attempt.
type envelope struct {
	Action         event.Action    `json:"action"`
	Type           string          `json:"type"`
	Actor          json.RawMessage `json:"actor"`
	CreatedAt      string          `json:"createdAt"`
	Data           json.RawMessage `json:"data"`
	URL            *string         `json:"url"`
	UpdatedFrom    json.RawMessage `json:"updatedFrom,omitempty"`
	OrganizationID uuid.UUID       `json:"organizationId"`
	WebhookID      uuid.UUID       `json:"webhookId"`
}

// Emit records a change for every matching webhook: one delivery row and one
// River job each, in the caller's transaction. It implements event.Emitter.
// An error must fail the change so that no event is lost.
func (s *Service) Emit(ctx context.Context, tx pgx.Tx, c event.Change) error {
	db := s.q.WithTx(tx)
	// Labels are workspace-wide: their events go to every scope.
	anyScope := c.Resource == event.Label
	private := map[uuid.UUID]bool{}
	if !anyScope && len(c.ProjectIDs) > 0 {
		ids, err := db.PrivateProjectIDs(ctx, c.ProjectIDs)
		if err != nil {
			return fmt.Errorf("private projects: %w", err)
		}
		for _, id := range ids {
			private[id] = true
		}
	}
	// The match key-shares the webhook rows, the lock the delivery insert's
	// foreign key takes later, so a webhook being deleted is skipped.
	hooks, err := db.MatchWebhooks(ctx, q.MatchWebhooksParams{
		Resource:     string(c.Resource),
		ProjectIds:   c.ProjectIDs,
		AnyScope:     anyScope,
		ScopePrivate: len(c.ProjectIDs) > 0 && private[c.ProjectIDs[len(c.ProjectIDs)-1]],
	})
	if err != nil {
		return fmt.Errorf("match webhooks: %w", err)
	}
	if len(hooks) == 0 {
		return nil
	}
	if s.opts.Builder == nil || s.opts.Queue == nil {
		return errors.New("webhook: builder and queue are required")
	}
	// A move out of a private project reaches webhooks not scoped to it built
	// from a change that does not name it. Each form is built once, when needed;
	// forms is keyed by whether the project left is hidden.
	source := movedOutOfPrivate(c, private)
	forms := make(map[bool]Built, 2)
	jobs := make([]river.InsertManyParams, 0, len(hooks))
	for _, h := range hooks {
		hide := source != nil && (h.ProjectID == nil || *h.ProjectID != *source)
		built, ok := forms[hide]
		if !ok {
			change := c
			if hide {
				change = withoutSource(c)
			}
			if built, err = s.opts.Builder.Build(ctx, db, change); err != nil {
				return fmt.Errorf("build payload: %w", err)
			}
			forms[hide] = built
		}
		payload, err := json.Marshal(envelope{
			Action: c.Action, Type: built.Type, Actor: built.Actor, CreatedAt: c.At.UTC().Format(dateTimeLayout),
			Data: built.Data, URL: built.URL, UpdatedFrom: built.UpdatedFrom,
			OrganizationID: h.WorkspaceID, WebhookID: h.ID,
		})
		if err != nil {
			return fmt.Errorf("encode payload: %w", err)
		}
		id, err := db.InsertDelivery(ctx, q.InsertDeliveryParams{
			WebhookID: h.ID, Resource: string(c.Resource), Action: string(c.Action),
			EntityID: &c.EntityID, Payload: payload, CreatedAt: c.At,
		})
		if err != nil {
			return fmt.Errorf("insert delivery: %w", err)
		}
		jobs = append(jobs, river.InsertManyParams{Args: DeliveryArgs{DeliveryID: id}})
	}
	if _, err := s.opts.Queue.InsertManyTx(ctx, tx, jobs); err != nil {
		return fmt.Errorf("queue deliveries: %w", err)
	}
	return nil
}

// movedOutOfPrivate is the private project a move left; nil for any other change.
func movedOutOfPrivate(c event.Change, private map[uuid.UUID]bool) *uuid.UUID {
	if len(c.ProjectIDs) != 2 || c.ProjectIDs[0] == c.ProjectIDs[1] || !private[c.ProjectIDs[0]] {
		return nil
	}
	return &c.ProjectIDs[0]
}

// sourceKeys are the diff keys of a moved issue whose previous values belong
// to the project it left: the project, its number there, its state and the
// completion times that state set, its milestone, its parent and the assignee
// who cannot see the target. TestSourceKeysCoverIssueHistory makes every new
// issue history key take a side.
var sourceKeys = []string{
	"projectId", "number", "stateId", "completedAt", "canceledAt", "milestoneId", "parentId", "assigneeId",
}

// withoutSource is a move without the previous values that name the project
// the issue left.
func withoutSource(c event.Change) event.Change {
	diff := maps.Clone(c.Diff)
	for _, k := range sourceKeys {
		delete(diff, k)
	}
	c.Diff = diff
	return c
}
