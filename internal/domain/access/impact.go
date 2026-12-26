package access

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/store/q"
)

// Loss is what a change of a project's visibility or members would take
// away: the active users who would lose sight of it, the live issues that
// would be unassigned and the milestones that would lose their lead.
type Loss struct {
	Users, Issues, Milestones int
}

// Impact returns what turning the project to visibility and removing removed
// (nil: no one) from its members would take away, by the same rule the change
// applies. It does not check who asks: callers do.
func Impact(ctx context.Context, db *q.Queries, projectID uuid.UUID, visibility Visibility, removed *uuid.UUID) (Loss, error) {
	r, err := db.AccessImpact(ctx, q.AccessImpactParams{ProjectID: projectID, Visibility: string(visibility), RemovedUser: removed})
	if err != nil {
		return Loss{}, fmt.Errorf("access impact: %w", err)
	}
	return Loss{Users: int(r.UsersLosingAccess), Issues: int(r.IssuesUnassigned), Milestones: int(r.MilestonesLeadCleared)}, nil
}

// MoveLoss is what moving issues into another project would take away: the
// users who would be unassigned, by name, and the number of other followers
// who would lose sight of them.
type MoveLoss struct {
	Unassigned []uuid.UUID
	Followers  int
}

// MoveImpact returns what moving the live issues issueIDs (an issue and the
// sub-issues that move with it) into project to would take away, by the rule
// UnassignHidden applies. It does not check who asks: callers do.
func MoveImpact(ctx context.Context, db *q.Queries, issueIDs []uuid.UUID, to uuid.UUID) (MoveLoss, error) {
	rows, err := db.MoveImpactUnassigned(ctx, q.MoveImpactUnassignedParams{IssueIds: issueIDs, ToProject: to})
	if err != nil {
		return MoveLoss{}, fmt.Errorf("move impact unassigned: %w", err)
	}
	n, err := db.MoveImpactFollowers(ctx, q.MoveImpactFollowersParams{IssueIds: issueIDs, ToProject: to})
	if err != nil {
		return MoveLoss{}, fmt.Errorf("move impact followers: %w", err)
	}
	out := MoveLoss{Unassigned: make([]uuid.UUID, len(rows)), Followers: int(n)}
	for i, r := range rows {
		out.Unassigned[i] = r.ID
	}
	return out, nil
}
