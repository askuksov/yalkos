package project

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// MemberIDs lists the project's members in the order they joined.
func (s *Service) MemberIDs(ctx context.Context, projectID uuid.UUID) ([]uuid.UUID, error) {
	ids, err := s.q.ListProjectMemberIDs(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("project members: %w", err)
	}
	return ids, nil
}

// AddMember adds an active user to the project (idempotent). In a workspace
// project admins add anyone and every user may add themselves (join); in a
// private project everyone who can see it adds anyone, and the others cannot
// join a project they do not see (not found).
func (s *Service) AddMember(ctx context.Context, actor account.User, projectID, userID uuid.UUID) error {
	return s.changeMembers(ctx, actor, projectID, userID, true, func(tx *q.Queries) error {
		u, err := tx.GetUserByID(ctx, userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return kit.Input("userId", kit.ReasonNotFound, "no such user")
		}
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}
		if u.Disabled {
			return kit.Input("userId", kit.ReasonNotAllowed, "user is disabled")
		}
		return tx.AddProjectMember(ctx, q.AddProjectMemberParams{ProjectID: projectID, UserID: userID, Now: s.now()})
	})
}

// RemoveMember removes a user from the project (idempotent). Admins remove
// anyone; every user may remove themselves (leave), the last member too.
// Removed users who no longer see a private project are unassigned from its
// issues.
func (s *Service) RemoveMember(ctx context.Context, actor account.User, projectID, userID uuid.UUID) error {
	return s.changeMembers(ctx, actor, projectID, userID, false, func(tx *q.Queries) error {
		return tx.RemoveProjectMember(ctx, q.RemoveProjectMemberParams{ProjectID: projectID, UserID: userID})
	})
}

// changeMembers runs change under the project lock and audits the member
// list. A project the actor cannot see is not found before any rule applies.
func (s *Service) changeMembers(ctx context.Context, actor account.User, projectID, userID uuid.UUID, adding bool, change func(*q.Queries) error) error {
	return s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		p, err := s.LockWritable(ctx, tx, access.Of(actor), projectID)
		if err != nil {
			return err
		}
		private := p.Visibility == string(access.Private)
		if userID != actor.ID && !actor.IsAdmin() && (!adding || !private) {
			return kit.ErrForbidden
		}
		c, changed, err := memberChange(ctx, tx, projectID, func() error { return change(tx) })
		if err != nil || !changed {
			return err
		}
		if private {
			// Who sees the project changed: the events below already go by
			// the new member list.
			if err := s.publishAccess(ctx, tx, actor.ID); err != nil {
				return err
			}
		}
		now := s.now()
		if err := audit.Record(ctx, tx, audit.Event{
			EntityType: "project", Action: "update", EntityID: projectID, ProjectID: &projectID, ActorID: &actor.ID,
			Changes: map[string]audit.Change{"members": c}, At: now,
		}); err != nil {
			return err
		}
		if !adding && private {
			if err := s.unassignHidden(ctx, ptx, tx, []uuid.UUID{projectID}, nil, actor.ID, now); err != nil {
				return err
			}
		}
		return s.publishProject(ctx, tx, actor.ID, "update", projectID)
	})
}

// memberChange runs change and returns the change of the project's member
// list, with changed false when the list stayed the same.
func memberChange(ctx context.Context, tx *q.Queries, projectID uuid.UUID, change func() error) (audit.Change, bool, error) {
	before, err := tx.ListProjectMemberIDs(ctx, projectID)
	if err != nil {
		return audit.Change{}, false, fmt.Errorf("project members: %w", err)
	}
	if err := change(); err != nil {
		return audit.Change{}, false, err
	}
	after, err := tx.ListProjectMemberIDs(ctx, projectID)
	if err != nil {
		return audit.Change{}, false, fmt.Errorf("project members: %w", err)
	}
	if slices.Equal(before, after) {
		return audit.Change{}, false, nil
	}
	return audit.Change{From: nonNil(before), To: nonNil(after)}, true, nil
}

// unassignHidden unassigns, by actor, the issues of projectIDs whose assignee
// no longer sees the issue's project and clears the lead of their milestones
// whose lead no longer sees it, and reports each as an ordinary issue or
// milestone update; issueIDs narrows the issues to those (nil for all), the
// milestones are always all of the projects'. Every path that takes access
// away runs through here. The caller holds the projects' locks.
func (s *Service) unassignHidden(ctx context.Context, ptx pgx.Tx, tx *q.Queries, projectIDs, issueIDs []uuid.UUID, actor uuid.UUID, now time.Time) error {
	rows, err := access.UnassignHidden(ctx, tx, projectIDs, issueIDs, &actor, now)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.emit(ctx, ptx, event.Change{
			Resource: event.Issue, Action: event.Update, EntityID: r.IssueID, ProjectIDs: []uuid.UUID{r.ProjectID},
			ActorID: actor, At: now, Diff: map[string]audit.Change{"assigneeId": {From: r.UserID, To: nil}},
			PrevUpdatedAt: r.PrevUpdatedAt,
		}); err != nil {
			return err
		}
	}
	leads, err := access.ClearHiddenLeads(ctx, tx, projectIDs, &actor, now)
	if err != nil {
		return err
	}
	for _, r := range leads {
		if err := s.emit(ctx, ptx, event.Change{
			Resource: event.Milestone, Action: event.Update, EntityID: r.MilestoneID, ProjectIDs: []uuid.UUID{r.ProjectID},
			ActorID: actor, At: now, Diff: map[string]audit.Change{"leadId": {From: r.UserID, To: nil}},
			PrevUpdatedAt: r.PrevUpdatedAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// UnassignDemoted unassigns userID, who has just lost the Owner or Admin
// role, from the issues of the private projects they no longer see and
// clears them as lead of those projects' milestones, by actor, in the role
// change's transaction. Every project is locked first, in id order (the
// order of every writer that holds several projects), and only then are the
// user's issues and milestones read: an assignment, a member removal or a
// visibility change runs under its project's lock, so it either commits
// before this and is seen here, or waits and then sees the new role.
//
// Lock order: the user row is locked before the projects, so no writer
// holding a project lock may lock a user row in a mode that conflicts with
// NO KEY UPDATE. A project created after the lock snapshot can still get a
// stale assignee (a narrow window, not a leak).
func (s *Service) UnassignDemoted(ctx context.Context, ptx pgx.Tx, tx *q.Queries, userID, actor uuid.UUID) error {
	if _, err := tx.LockAllProjects(ctx); err != nil {
		return fmt.Errorf("lock projects: %w", err)
	}
	assigned, err := tx.ListAssignedIssues(ctx, userID)
	if err != nil {
		return fmt.Errorf("assigned issues: %w", err)
	}
	projectIDs, err := tx.ListLedMilestoneProjects(ctx, &userID)
	if err != nil {
		return fmt.Errorf("led milestones: %w", err)
	}
	if len(assigned) == 0 && len(projectIDs) == 0 {
		return nil
	}
	// No issue ids would mean every issue of the projects: an empty list
	// narrows to none.
	issueIDs := make([]uuid.UUID, len(assigned))
	for i, a := range assigned {
		issueIDs[i] = a.ID
		if !slices.Contains(projectIDs, a.ProjectID) {
			projectIDs = append(projectIDs, a.ProjectID)
		}
	}
	return s.unassignHidden(ctx, ptx, tx, projectIDs, issueIDs, actor, s.now())
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// MemberIDsByProjects returns each project's member ids in join order.
func (s *Service) MemberIDsByProjects(ctx context.Context, projectIDs []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	rows, err := s.q.ListProjectMembersByProjectIDs(ctx, projectIDs)
	if err != nil {
		return nil, fmt.Errorf("project members: %w", err)
	}
	out := make(map[uuid.UUID][]uuid.UUID, len(projectIDs))
	for _, r := range rows {
		out[r.ProjectID] = append(out[r.ProjectID], r.UserID)
	}
	return out, nil
}

// AccessImpact returns what turning the project to visibility (nil: as it is)
// and removing removeUser (nil: no one) would take away, for the dialogs that
// confirm such a change. A project the actor cannot see is not found; a new
// visibility is for the Owner and Admins only, a removal also for members.
func (s *Service) AccessImpact(ctx context.Context, actor account.User, projectID uuid.UUID, visibility *string, removeUser *uuid.UUID) (access.Loss, error) {
	v := access.Of(actor)
	p, err := s.q.GetProject(ctx, q.GetProjectParams{ID: projectID, Viewer: v.User, SeesAll: v.All})
	if errors.Is(err, pgx.ErrNoRows) {
		return access.Loss{}, kit.NotFoundError{Entity: "Project"}
	}
	if err != nil {
		return access.Loss{}, fmt.Errorf("get project: %w", err)
	}
	target := p.Visibility
	if visibility != nil {
		if err := checkVisibility(*visibility); err != nil {
			return access.Loss{}, err
		}
		if !actor.IsAdmin() {
			return access.Loss{}, kit.ErrForbidden
		}
		target = *visibility
	}
	if !actor.IsAdmin() {
		members, err := s.MemberIDs(ctx, projectID)
		if err != nil {
			return access.Loss{}, err
		}
		if !slices.Contains(members, actor.ID) {
			return access.Loss{}, kit.ErrForbidden
		}
	}
	return access.Impact(ctx, s.q, projectID, access.Visibility(target), removeUser)
}
