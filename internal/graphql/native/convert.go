package native

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
)

// Project is the GraphQL Project; states and members resolve lazily.
type Project struct {
	ID          string
	Key, Name   string
	Description string
	Icon, Color *string
	ArchivedAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Visibility  ProjectVisibility

	uid uuid.UUID
}

// State is the GraphQL State; project resolves through the loader.
type State struct {
	ID        string
	Name      string
	Type      StateType
	Color     string
	Position  int
	IsDefault bool

	projectID uuid.UUID
}

func projectOut(p project.Project) *Project {
	return &Project{
		ID: p.ID.String(), Key: p.Key, Name: p.Name, Description: p.Description, Icon: p.Icon, Color: p.Color,
		ArchivedAt: p.ArchivedAt, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		Visibility: visibilityOut(p.Visibility), uid: p.ID,
	}
}

func visibilityOut(v access.Visibility) ProjectVisibility {
	return ProjectVisibility(strings.ToUpper(string(v)))
}

// visibilityIn maps an optional visibility input to the domain's value.
func visibilityIn(v *ProjectVisibility) *string {
	if v == nil {
		return nil
	}
	s := strings.ToLower(string(*v))
	return &s
}

func stateOut(s project.State) *State {
	return &State{
		ID: s.ID.String(), Name: s.Name, Type: stateTypeOut(s.Type), Color: s.Color,
		Position: s.Position, IsDefault: s.IsDefault, projectID: s.ProjectID,
	}
}

func statesOut(in []project.State) []State {
	out := make([]State, 0, len(in))
	for _, s := range in {
		out = append(out, *stateOut(s))
	}
	return out
}

func stateTypeOut(t project.StateType) StateType { return StateType(strings.ToUpper(string(t))) }
func stateTypeIn(t StateType) project.StateType  { return project.StateType(strings.ToLower(string(t))) }

// optString is nil for an empty string.
func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// emailStatusOut maps an invite email status; anything other than pending,
// sent or failed shows as no status.
func emailStatusOut(s string) *EmailStatus {
	var out EmailStatus
	switch s {
	case "pending":
		out = EmailStatusPending
	case "sent":
		out = EmailStatusSent
	case "failed":
		out = EmailStatusFailed
	default:
		return nil
	}
	return &out
}

func pageArgs(first *int, after *string, last *int, before *string) page.Args {
	return page.Args{First: first, After: after, Last: last, Before: before}
}

func pageInfoOut(i page.Info) *PageInfo {
	return &PageInfo{HasNextPage: i.HasNext, HasPreviousPage: i.HasPrev, StartCursor: i.Start, EndCursor: i.End}
}

// notNull reads a nullable input field that may be omitted but not set to null.
func notNull[T any](field string, o graphql.Omittable[*T]) (*T, error) {
	v, set := o.ValueOK()
	if set && v == nil {
		return nil, kit.Input(field, kit.ReasonRequired, "cannot be null")
	}
	return v, nil
}

// optOf turns an omittable input field into a patch field (explicit null clears).
func optOf[T any](o graphql.Omittable[*T]) kit.Opt[T] {
	v, set := o.ValueOK()
	return kit.Opt[T]{Set: set, Value: v}
}

func parseIDs(field string, ids []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))
	for _, s := range ids {
		id, err := parseID(field, s)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func parseOptID(field string, s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := parseID(field, *s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// Issue is the GraphQL Issue; related entities resolve through loaders.
type Issue struct {
	ID          string
	Identifier  string
	Number      int
	Title       string
	Description string
	Priority    int
	DueDate     *Date
	SortOrder   float64
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CompletedAt *time.Time
	CanceledAt  *time.Time

	uid, projectID, stateID, creatorID uuid.UUID
	assigneeID, parentID, milestoneID  *uuid.UUID
	// labelIDs is set when the issue came from a write (else loaded per page).
	labelIDs []uuid.UUID
}

// HistoryEntry is one audit event; actor resolves through the user loader.
type HistoryEntry struct {
	ID        string
	Action    string
	Changes   []FieldChange
	Names     []HistoryName
	CreatedAt time.Time

	actorID *uuid.UUID
}

func issueOut(i issue.Issue) *Issue {
	out := &Issue{
		ID: i.ID.String(), Identifier: i.Identifier, Number: i.Number, Title: i.Title, Description: i.Description,
		Priority: i.Priority, SortOrder: i.SortOrder, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
		CompletedAt: i.CompletedAt, CanceledAt: i.CanceledAt,
		uid: i.ID, projectID: i.ProjectID, stateID: i.StateID, creatorID: i.CreatorID,
		assigneeID: i.AssigneeID, parentID: i.ParentID, milestoneID: i.MilestoneID, labelIDs: i.LabelIDs,
	}
	if i.DueDate != nil {
		d := Date(*i.DueDate)
		out.DueDate = &d
	}
	return out
}

// IssueConnection is a page of issues; totalCount counts with filter lazily.
type IssueConnection struct {
	Nodes    []Issue
	Edges    []IssueEdge
	PageInfo *PageInfo

	filter issue.Filter
}

func issueConnOut(res page.Result[issue.Issue], f issue.Filter) *IssueConnection {
	conn := &IssueConnection{
		Nodes:    make([]Issue, 0, len(res.Items)),
		Edges:    make([]IssueEdge, 0, len(res.Items)),
		PageInfo: pageInfoOut(res.Info),
		filter:   f,
	}
	for n, i := range res.Items {
		node := issueOut(i)
		conn.Nodes = append(conn.Nodes, *node)
		conn.Edges = append(conn.Edges, IssueEdge{Node: node, Cursor: res.Cursors[n]})
	}
	return conn
}

// jsonText returns a stored JSON value as text; absent or JSON null is nil.
func jsonText(raw json.RawMessage) *string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	s := string(raw)
	return &s
}

func historyEntryOut(e audit.Entry) *HistoryEntry {
	changes := make([]FieldChange, 0, len(e.Changes))
	for _, c := range e.Changes {
		changes = append(changes, FieldChange{
			Field: c.Field, From: jsonText(c.From), To: jsonText(c.To), FromHidden: c.FromHidden, ToHidden: c.ToHidden,
		})
	}
	names := make([]HistoryName, 0, len(e.Names))
	for _, n := range e.Names {
		if n.Hidden {
			// Neither the id nor the name of what the viewer cannot see.
			names = append(names, HistoryName{Hidden: true})
			continue
		}
		id, name := n.ID.String(), n.Name
		names = append(names, HistoryName{ID: &id, Name: &name, Type: n.Type})
	}
	return &HistoryEntry{ID: e.ID.String(), Action: e.Action, Changes: changes, Names: names, CreatedAt: e.At, actorID: e.ActorID}
}

func historyOut(res page.Result[audit.Entry]) *HistoryConnection {
	conn := &HistoryConnection{
		Nodes:    make([]HistoryEntry, 0, len(res.Items)),
		Edges:    make([]HistoryEdge, 0, len(res.Items)),
		PageInfo: pageInfoOut(res.Info),
	}
	for n, e := range res.Items {
		node := historyEntryOut(e)
		conn.Nodes = append(conn.Nodes, *node)
		conn.Edges = append(conn.Edges, HistoryEdge{Node: node, Cursor: res.Cursors[n]})
	}
	return conn
}
