// Package live publishes a thin event for every change, in the transaction
// that makes it, so that connected clients can refresh what they show.
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Kind is the kind of entity an event is about.
type Kind string

// Kinds.
const (
	KindIssue      Kind = "issue"
	KindComment    Kind = "comment"
	KindLabel      Kind = "label"
	KindMilestone  Kind = "milestone"
	KindState      Kind = "state"
	KindProject    Kind = "project"
	KindAttachment Kind = "attachment"
	KindGitLink    Kind = "gitlink"
	// KindInbox tells one person, Event.UserID, that their inbox changed.
	KindInbox Kind = "inbox"
	// KindReset tells clients to drop what they know and reload.
	KindReset Kind = "reset"
	// KindAccess tells the hub that who can see which project may have
	// changed: a private project's members, a project's visibility or a
	// user's role. The hub reads the rule's data again and resets the streams
	// of the users it changed for; the event itself reaches no client.
	KindAccess Kind = "access"
)

// timeFormat is the layout of Event.At on the wire: UTC with milliseconds.
const timeFormat = "2006-01-02T15:04:05.000Z"

// Event is what is sent to clients; it carries ids, never entity contents.
type Event struct {
	Kind Kind
	// Action is create, update or remove; empty for a reset.
	Action     string
	ID         uuid.UUID
	ProjectIDs []uuid.UUID
	IssueID    *uuid.UUID
	// MilestoneID is set for events that concern a milestone's issues.
	MilestoneID *uuid.UUID
	ActorID     *uuid.UUID
	// UserID, when set, is the only person the event is sent to; events
	// without it go to everyone.
	UserID *uuid.UUID
	// Via is the channel the change came through, Client the id the sender of
	// the change gave itself, so that it can tell its own changes apart.
	Via    string
	Client string
	At     time.Time
}

// forUser tells whether e is meant for user: events without a UserID are for
// everyone.
func (e Event) forUser(user uuid.UUID) bool { return e.UserID == nil || *e.UserID == user }

// wire is Event as it is written to JSON.
type wire struct {
	Kind        Kind        `json:"kind"`
	Action      string      `json:"action,omitempty"`
	ID          *uuid.UUID  `json:"id,omitempty"`
	ProjectIDs  []uuid.UUID `json:"projectIds,omitempty"`
	IssueID     *uuid.UUID  `json:"issueId,omitempty"`
	MilestoneID *uuid.UUID  `json:"milestoneId,omitempty"`
	ActorID     *uuid.UUID  `json:"actorId,omitempty"`
	UserID      *uuid.UUID  `json:"userId,omitempty"`
	Via         string      `json:"via,omitempty"`
	Client      string      `json:"client,omitempty"`
	At          string      `json:"at"`
}

// MarshalJSON implements json.Marshaler.
func (e Event) MarshalJSON() ([]byte, error) {
	var id *uuid.UUID
	if e.ID != uuid.Nil {
		id = &e.ID
	}
	return json.Marshal(wire{
		Kind: e.Kind, Action: e.Action, ID: id, ProjectIDs: e.ProjectIDs,
		IssueID: e.IssueID, MilestoneID: e.MilestoneID, ActorID: e.ActorID,
		UserID: e.UserID, Via: e.Via, Client: e.Client, At: e.At.UTC().Format(timeFormat),
	})
}

// UnmarshalJSON implements json.Unmarshaler; it reads what MarshalJSON writes.
func (e *Event) UnmarshalJSON(b []byte) error {
	var w wire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*e = Event{
		Kind: w.Kind, Action: w.Action, ProjectIDs: w.ProjectIDs, IssueID: w.IssueID,
		MilestoneID: w.MilestoneID, ActorID: w.ActorID, UserID: w.UserID, Via: w.Via, Client: w.Client,
	}
	if w.ID != nil {
		e.ID = *w.ID
	}
	if w.At != "" {
		at, err := time.Parse(time.RFC3339Nano, w.At)
		if err != nil {
			return fmt.Errorf("live: event time: %w", err)
		}
		e.At = at
	}
	return nil
}

// Origin tells where a change came from.
type Origin struct {
	// Via is web, mcp, api, cli or the git provider.
	Via string
	// Client is the sender's own id for itself.
	Client string
}

type originKey struct{}

// WithOrigin returns ctx that carries o.
func WithOrigin(ctx context.Context, o Origin) context.Context {
	return context.WithValue(ctx, originKey{}, o)
}

// OriginFrom returns the origin in ctx, or Via "cli" when there is none: code
// outside any request is a command-line run.
func OriginFrom(ctx context.Context) Origin {
	if o, ok := ctx.Value(originKey{}).(Origin); ok && o.Via != "" {
		return o
	}
	return Origin{Via: "cli"}
}
