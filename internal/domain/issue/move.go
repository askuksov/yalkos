package issue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Move moves an issue with all its live descendants to another project. Each
// moved issue gets the target's next number; old identifiers keep resolving.
// stateID (a target state) applies to the moved issue only; otherwise, and
// always for descendants, the state maps by name, then by type. A moved issue
// whose assignee cannot see the target loses the assignee; the assignee's
// subscription stays.
func (s *Service) Move(ctx context.Context, actor account.User, id, toProject uuid.UUID, stateID *uuid.UUID) (Issue, error) {
	var out Issue
	err := s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		root, target, err := s.lockForMove(ctx, tx, access.Of(actor), id, toProject)
		if err != nil {
			return err
		}
		var explicit *q.State
		if stateID != nil {
			st, err := stateFor(ctx, tx, access.Of(actor), toProject, stateID)
			if err != nil {
				return err
			}
			explicit = &st
		}
		targetStates, err := tx.ListStates(ctx, toProject)
		if err != nil {
			return fmt.Errorf("list states: %w", err)
		}
		descendants, err := tx.IssueDescendantIDs(ctx, root.ID)
		if err != nil {
			return fmt.Errorf("issue descendants: %w", err)
		}
		now := s.now()
		ids := append([]uuid.UUID{root.ID}, descendants...)
		// History entries of the whole subtree are written at the end, in one
		// names lookup and one insert.
		events := make([]audit.Event, 0, len(ids))
		changes := make([]event.Change, 0, len(ids))
		for n, issueID := range ids {
			row, err := tx.GetIssueForUpdate(ctx, issueID)
			if err != nil {
				return fmt.Errorf("lock issue: %w", err)
			}
			before := toIssue(row.Issue, row.ProjectKey)
			from, err := tx.GetState(ctx, before.StateID)
			if err != nil {
				return fmt.Errorf("get state: %w", err)
			}
			to := mapState(from, targetStates)
			if n == 0 && explicit != nil {
				to = *explicit
			}
			number, err := tx.NextIssueNumber(ctx, toProject)
			if err != nil {
				return fmt.Errorf("next issue number: %w", err)
			}
			if err := tx.InsertIssueNumber(ctx, q.InsertIssueNumberParams{ProjectID: toProject, Number: number, IssueID: issueID}); err != nil {
				return fmt.Errorf("issue number: %w", err)
			}
			parent := before.ParentID
			if n == 0 {
				parent = nil
			}
			completed, canceled := project.CompletionTimes(project.StateType(from.Type), project.StateType(to.Type),
				before.CompletedAt, before.CanceledAt, now)
			moved, err := tx.MoveIssue(ctx, q.MoveIssueParams{
				ID: issueID, ProjectID: toProject, Number: number, StateID: to.ID, ParentID: parent,
				CompletedAt: completed, CanceledAt: canceled, Now: now,
			})
			if err != nil {
				return fmt.Errorf("move issue: %w", err)
			}
			after := toIssue(moved, target.Key)
			diff := audit.Diff(snapshot(before), snapshot(after))
			events = append(events, issueEvent(actor, after, "update", diff, now))
			changes = append(changes, event.Change{
				Resource: event.Issue, Action: event.Update, EntityID: issueID,
				ProjectIDs: []uuid.UUID{before.ProjectID, toProject}, ActorID: actor.ID, At: now,
				Diff: diff, PrevUpdatedAt: before.UpdatedAt,
			})
			if n == 0 {
				out = after
			}
		}
		if err := audit.RecordMany(ctx, tx, events); err != nil {
			return err
		}
		// The unassignment has its own history entry; the change reported
		// for each moved issue carries both.
		unassigned, err := access.UnassignHidden(ctx, tx, []uuid.UUID{toProject}, ids, &actor.ID, now)
		if err != nil {
			return err
		}
		lost := make(map[uuid.UUID]uuid.UUID, len(unassigned))
		for _, u := range unassigned {
			lost[u.IssueID] = u.UserID
		}
		if _, ok := lost[out.ID]; ok {
			out.AssigneeID = nil
		}
		for _, c := range changes {
			if user, ok := lost[c.EntityID]; ok {
				if c.Diff == nil {
					c.Diff = map[string]audit.Change{}
				}
				c.Diff["assigneeId"] = audit.Change{From: user, To: nil}
			}
			if err := s.emit(ctx, ptx, c); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Issue{}, err
	}
	return out, nil
}

// lockForMove locks source and target projects in UUID order (no deadlock
// between opposite moves), then the issue row. Both projects must be writable.
// An issue moved meanwhile starts the transaction over (errMovedMeanwhile).
// Both projects must be ones v can see: an issue of a hidden project is not
// found, a hidden target reads as a missing projectId.
func (s *Service) lockForMove(ctx context.Context, tx *q.Queries, v access.Viewer, id, toProject uuid.UUID) (q.Issue, q.Project, error) {
	row, err := getIssue(ctx, tx, v, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return q.Issue{}, q.Project{}, errNotFound
	}
	if err != nil {
		return q.Issue{}, q.Project{}, fmt.Errorf("get issue: %w", err)
	}
	source := row.Issue.ProjectID
	if source == toProject {
		return q.Issue{}, q.Project{}, kit.Input("projectId", kit.ReasonNotAllowed, "issue is already in this project")
	}
	ids := []uuid.UUID{source, toProject}
	if bytes.Compare(ids[1][:], ids[0][:]) < 0 {
		ids[0], ids[1] = ids[1], ids[0]
	}
	var target q.Project
	for _, pid := range ids {
		if pid == source {
			// Seen just now; it can only have turned hidden meanwhile.
			if _, err := s.projects.LockWritable(ctx, tx, v, pid); errors.Is(err, kit.ErrNotFound) {
				return q.Issue{}, q.Project{}, errNotFound
			} else if err != nil {
				return q.Issue{}, q.Project{}, err
			}
			continue
		}
		p, err := s.lockProject(ctx, tx, v, pid)
		if err != nil {
			return q.Issue{}, q.Project{}, err
		}
		if pid == toProject {
			target = p
		}
	}
	locked, err := tx.GetIssueForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return q.Issue{}, q.Project{}, errNotFound
	}
	if err != nil {
		return q.Issue{}, q.Project{}, fmt.Errorf("lock issue: %w", err)
	}
	if locked.Issue.ProjectID != source {
		return q.Issue{}, q.Project{}, errMovedMeanwhile
	}
	return locked.Issue, target, nil
}

// mapState picks the target state with the same name (case-insensitive),
// else the first (lowest position) state of the same type.
func mapState(from q.State, target []q.State) q.State {
	for _, st := range target {
		if strings.EqualFold(st.Name, from.Name) {
			return st
		}
	}
	for _, st := range target {
		if st.Type == from.Type {
			return st
		}
	}
	// Unreachable: every project keeps at least one state of each type.
	return target[0]
}

// MoveImpact returns what moving the issue with its live sub-issues into
// toProject would take away, for the dialog that confirms a move. An issue or
// a target the actor cannot see is not found; an archived target is refused
// as Move refuses it.
func (s *Service) MoveImpact(ctx context.Context, actor account.User, id, toProject uuid.UUID) (access.MoveLoss, error) {
	v := access.Of(actor)
	if _, err := getIssue(ctx, s.q, v, id); errors.Is(err, pgx.ErrNoRows) {
		return access.MoveLoss{}, errNotFound
	} else if err != nil {
		return access.MoveLoss{}, fmt.Errorf("get issue: %w", err)
	}
	target, err := s.q.GetProject(ctx, q.GetProjectParams{ID: toProject, Viewer: v.User, SeesAll: v.All})
	if errors.Is(err, pgx.ErrNoRows) {
		return access.MoveLoss{}, kit.NotFoundError{Entity: "Project"}
	}
	if err != nil {
		return access.MoveLoss{}, fmt.Errorf("get project: %w", err)
	}
	if target.ArchivedAt != nil {
		return access.MoveLoss{}, project.ArchivedErr()
	}
	descendants, err := s.q.IssueDescendantIDs(ctx, id)
	if err != nil {
		return access.MoveLoss{}, fmt.Errorf("issue descendants: %w", err)
	}
	return access.MoveImpact(ctx, s.q, append([]uuid.UUID{id}, descendants...), toProject)
}
