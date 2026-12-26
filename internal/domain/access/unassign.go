package access

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Unassigned is an issue whose assignee lost sight of its project and was
// unassigned; UserID is that former assignee and PrevUpdatedAt the issue's
// updated_at before the change.
type Unassigned struct {
	IssueID, ProjectID, UserID uuid.UUID
	PrevUpdatedAt              time.Time
}

// UnassignHidden clears the assignee of the live issues of projectIDs whose
// assignee cannot see the issue's project, and records an "update" history
// entry with the assignee change per issue (by actor, nil for the system).
// issueIDs narrows it to those issues; nil means every live issue of the
// projects. Callers report each returned row as an issue update.
func UnassignHidden(ctx context.Context, tx *q.Queries, projectIDs, issueIDs []uuid.UUID, actor *uuid.UUID, now time.Time) ([]Unassigned, error) {
	rows, err := tx.UnassignHidden(ctx, q.UnassignHiddenParams{
		Now: now, ProjectIds: projectIDs, AllIssues: issueIDs == nil, IssueIds: issueIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("unassign hidden: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]Unassigned, len(rows))
	events := make([]audit.Event, len(rows))
	for i, r := range rows {
		out[i] = Unassigned{IssueID: r.IssueID, ProjectID: r.ProjectID, UserID: r.UserID, PrevUpdatedAt: r.OldUpdatedAt}
		events[i] = audit.Event{
			EntityType: "issue", Action: "update", EntityID: r.IssueID, ProjectID: &out[i].ProjectID, ActorID: actor,
			Changes: map[string]audit.Change{"assigneeId": {From: r.UserID, To: nil}}, At: now,
		}
	}
	if err := audit.RecordMany(ctx, tx, events); err != nil {
		return nil, err
	}
	return out, nil
}

// ClearedLead is a milestone whose lead lost sight of its project and was
// cleared; UserID is that former lead and PrevUpdatedAt the milestone's
// updated_at before the change.
type ClearedLead struct {
	MilestoneID, ProjectID, UserID uuid.UUID
	PrevUpdatedAt                  time.Time
}

// ClearHiddenLeads clears the lead of the milestones of projectIDs whose lead
// cannot see the project, and records an "update" history entry with the
// lead change per milestone (by actor, nil for the system). Callers report
// each returned row as a milestone update.
func ClearHiddenLeads(ctx context.Context, tx *q.Queries, projectIDs []uuid.UUID, actor *uuid.UUID, now time.Time) ([]ClearedLead, error) {
	rows, err := tx.ClearHiddenLeads(ctx, q.ClearHiddenLeadsParams{Now: now, ProjectIds: projectIDs})
	if err != nil {
		return nil, fmt.Errorf("clear hidden leads: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]ClearedLead, len(rows))
	events := make([]audit.Event, len(rows))
	for i, r := range rows {
		out[i] = ClearedLead{MilestoneID: r.MilestoneID, ProjectID: r.ProjectID, UserID: r.UserID, PrevUpdatedAt: r.OldUpdatedAt}
		events[i] = audit.Event{
			EntityType: "milestone", Action: "update", EntityID: r.MilestoneID, ProjectID: &out[i].ProjectID, ActorID: actor,
			Changes: map[string]audit.Change{"leadId": {From: r.UserID, To: nil}}, At: now,
		}
	}
	if err := audit.RecordMany(ctx, tx, events); err != nil {
		return nil, err
	}
	return out, nil
}
