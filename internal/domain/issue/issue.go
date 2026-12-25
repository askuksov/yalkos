// Package issue implements issues and sub-issues.
package issue

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Issue is a live (not deleted) issue.
type Issue struct {
	ID, ProjectID, StateID, CreatorID uuid.UUID
	Number                            int
	// Identifier is KEY-N with the project's current key.
	Identifier, Title, Description string
	Priority                       int
	AssigneeID, ParentID           *uuid.UUID
	MilestoneID                    *uuid.UUID
	// LabelIDs (sorted) is filled by Create, Update and Get; lists load
	// labels in batches with Service.LabelIDs.
	LabelIDs                []uuid.UUID
	DueDate                 *time.Time
	SortOrder               float64
	CreatedAt, UpdatedAt    time.Time
	CompletedAt, CanceledAt *time.Time
}

// Linker links the actor's pending uploads to an issue inside the caller's
// transaction: the explicit ids and those found in markdown.
type Linker interface {
	Link(ctx context.Context, tx *q.Queries, actorID, issueID uuid.UUID, explicit []uuid.UUID, markdown string) error
}

// Service holds issue rules.
type Service struct {
	pool     *pgxpool.Pool
	q        *q.Queries
	projects *project.Service
	linker   Linker
	emitter  event.Emitter
	now      func() time.Time
}

// SetLinker connects attachments: uploads named by a new issue or a changed
// description get linked to the issue.
func (s *Service) SetLinker(l Linker) { s.linker = l }

// SetEmitter reports every issue change to e inside the transaction that made
// it; nil (the default) reports nothing.
func (s *Service) SetEmitter(e event.Emitter) { s.emitter = e }

func (s *Service) emit(ctx context.Context, tx pgx.Tx, c event.Change) error {
	if s.emitter == nil {
		return nil
	}
	if err := s.emitter.Emit(ctx, tx, c); err != nil {
		return fmt.Errorf("emit %s %s: %w", c.Resource, c.Action, err)
	}
	return nil
}

func (s *Service) link(ctx context.Context, tx *q.Queries, actor account.User, issueID uuid.UUID, explicit []uuid.UUID, md string) error {
	if s.linker == nil {
		return nil
	}
	return s.linker.Link(ctx, tx, actor.ID, issueID, explicit, md)
}

// New builds the service; now is the clock.
func New(pool *pgxpool.Pool, projects *project.Service, now func() time.Time) *Service {
	return &Service{pool: pool, q: q.New(pool), projects: projects, now: now}
}

// inTxWith runs fn in a transaction that starts over on kit.ErrStartOver; fn
// gets the pgx.Tx for the emitter too.
func (s *Service) inTxWith(ctx context.Context, fn func(pgx.Tx, *q.Queries) error) error {
	return kit.InTxWith(ctx, s.pool, s.q, fn)
}

func toIssue(i q.Issue, key string) Issue {
	return Issue{
		ID: i.ID, ProjectID: i.ProjectID, StateID: i.StateID, CreatorID: i.CreatorID,
		Number: int(i.Number), Identifier: fmt.Sprintf("%s-%d", key, i.Number),
		Title: i.Title, Description: i.Description, Priority: int(i.Priority),
		AssigneeID: i.AssigneeID, ParentID: i.ParentID, DueDate: i.DueDate, SortOrder: i.SortOrder,
		CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt, CompletedAt: i.CompletedAt, CanceledAt: i.CanceledAt,
		MilestoneID: i.MilestoneID,
	}
}

var errNotFound = kit.NotFoundError{Entity: "Issue"}

// errMovedMeanwhile starts a write over: the issue moved to another project
// while the write waited for it (see lockIssue).
var errMovedMeanwhile = fmt.Errorf("issue: moved to another project meanwhile: %w", kit.ErrStartOver)

func record(ctx context.Context, tx *q.Queries, actor account.User, i Issue, action string, changes map[string]audit.Change, at time.Time) error {
	return audit.Record(ctx, tx, issueEvent(actor, i, action, changes, at))
}

// issueEvent is the history entry of a change to i.
func issueEvent(actor account.User, i Issue, action string, changes map[string]audit.Change, at time.Time) audit.Event {
	return audit.Event{
		EntityType: "issue", Action: action, EntityID: i.ID, ProjectID: &i.ProjectID, ActorID: &actor.ID,
		Changes: changes, At: at,
	}
}

// lockProject locks a writable project referenced by an input field; one v
// cannot see reads as missing.
func (s *Service) lockProject(ctx context.Context, tx *q.Queries, v access.Viewer, id uuid.UUID) (q.Project, error) {
	p, err := s.projects.LockWritable(ctx, tx, v, id)
	if errors.Is(err, kit.ErrNotFound) {
		return q.Project{}, kit.Input("projectId", kit.ReasonNotFound, "no such project")
	}
	return p, err
}

// lockIssue locks the issue's project (writable) and then the live issue row.
// The project lock comes first so writers of one project never deadlock. An
// issue moved to another project while this waited starts the transaction
// over (errMovedMeanwhile) rather than locking that project on top. An issue
// of a project v cannot see is not found.
func (s *Service) lockIssue(ctx context.Context, tx *q.Queries, v access.Viewer, id uuid.UUID) (Issue, error) {
	row, err := getIssue(ctx, tx, v, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Issue{}, errNotFound
	}
	if err != nil {
		return Issue{}, fmt.Errorf("get issue: %w", err)
	}
	if _, err := s.projects.LockWritable(ctx, tx, v, row.Issue.ProjectID); errors.Is(err, kit.ErrNotFound) {
		return Issue{}, errNotFound
	} else if err != nil {
		return Issue{}, err
	}
	locked, err := tx.GetIssueForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Issue{}, errNotFound
	}
	if err != nil {
		return Issue{}, fmt.Errorf("lock issue: %w", err)
	}
	if locked.Issue.ProjectID != row.Issue.ProjectID {
		return Issue{}, errMovedMeanwhile
	}
	return toIssue(locked.Issue, locked.ProjectKey), nil
}

// LockForWrite locks a live issue and its writable project inside tx, for
// services that change what belongs to an issue (comments, attachments). Run
// tx with kit.InTx: an issue that moved meanwhile returns kit.ErrStartOver.
// An issue of a project v cannot see is not found.
func (s *Service) LockForWrite(ctx context.Context, tx *q.Queries, v access.Viewer, id uuid.UUID) (Issue, error) {
	return s.lockIssue(ctx, tx, v, id)
}

// getIssue reads a live issue of a project v can see.
func getIssue(ctx context.Context, db *q.Queries, v access.Viewer, id uuid.UUID) (q.GetIssueRow, error) {
	return db.GetIssue(ctx, q.GetIssueParams{ID: id, Viewer: v.User, SeesAll: v.All})
}

// liveIssue reads a live issue referenced by an input field; one of a project
// v cannot see reads as missing.
func liveIssue(ctx context.Context, tx *q.Queries, v access.Viewer, id uuid.UUID, field string) (q.Issue, error) {
	row, err := getIssue(ctx, tx, v, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return q.Issue{}, kit.Input(field, kit.ReasonNotFound, "no such issue")
	}
	if err != nil {
		return q.Issue{}, fmt.Errorf("get issue: %w", err)
	}
	return row.Issue, nil
}

// stateFor returns the given state of the project, or its default state; a
// state of a project v cannot see reads as a missing one.
func stateFor(ctx context.Context, tx *q.Queries, v access.Viewer, projectID uuid.UUID, stateID *uuid.UUID) (q.State, error) {
	if stateID == nil {
		st, err := tx.GetDefaultState(ctx, projectID)
		if err != nil {
			return q.State{}, fmt.Errorf("default state: %w", err)
		}
		return st, nil
	}
	st, err := tx.GetState(ctx, *stateID)
	if errors.Is(err, pgx.ErrNoRows) {
		return q.State{}, kit.Input("stateId", kit.ReasonNotFound, "no such state")
	}
	if err != nil {
		return q.State{}, fmt.Errorf("get state: %w", err)
	}
	if st.ProjectID != projectID {
		if err := access.Check(ctx, tx, v, st.ProjectID); errors.Is(err, kit.ErrNotFound) {
			return q.State{}, kit.Input("stateId", kit.ReasonNotFound, "no such state")
		} else if err != nil {
			return q.State{}, err
		}
		return q.State{}, kit.Input("stateId", kit.ReasonWrongProject, "state belongs to another project")
	}
	return st, nil
}

// checkAssignee validates the assignee of an issue of projectID (nil is
// none): an active user who can see the project.
func checkAssignee(ctx context.Context, tx *q.Queries, projectID uuid.UUID, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	u, err := tx.GetUserByID(ctx, *id)
	if errors.Is(err, pgx.ErrNoRows) {
		return kit.Input("assigneeId", kit.ReasonNotFound, "no such user")
	}
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if u.Disabled {
		return kit.Input("assigneeId", kit.ReasonNotAllowed, "user is disabled")
	}
	sees, err := access.UsersWhoCanSee(ctx, tx, projectID, []uuid.UUID{*id})
	if err != nil {
		return fmt.Errorf("assignee access: %w", err)
	}
	if !sees[*id] {
		return kit.Input("assigneeId", kit.ReasonNotMember, "user is not a member of this private project")
	}
	return nil
}

// checkMilestone validates a milestone of the issue's project (nil is none);
// one of a project v cannot see is not found. The caller holds the project
// lock, which milestone and state deletes also take, so the milestone cannot
// disappear between this check and the write.
func checkMilestone(ctx context.Context, tx *q.Queries, v access.Viewer, projectID uuid.UUID, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	m, err := tx.GetMilestone(ctx, q.GetMilestoneParams{ID: *id, Viewer: v.User, SeesAll: v.All})
	if errors.Is(err, pgx.ErrNoRows) {
		return kit.Input("milestoneId", kit.ReasonNotFound, "no such milestone")
	}
	if err != nil {
		return fmt.Errorf("get milestone: %w", err)
	}
	if m.ProjectID != projectID {
		return kit.Input("milestoneId", kit.ReasonWrongProject, "milestone belongs to another project")
	}
	return nil
}

// CreateInput is the new issue form. ProjectID may be omitted for a sub-issue;
// a sub-issue without MilestoneID gets its parent's milestone unless NoMilestone.
type CreateInput struct {
	ProjectID, ParentID, StateID, AssigneeID *uuid.UUID
	MilestoneID                              *uuid.UUID
	// NoMilestone: no milestone even for a sub-issue (MilestoneID must be nil).
	NoMilestone bool
	// LabelIDs without a type get the workspace's default type.
	LabelIDs []uuid.UUID
	// AttachmentIDs are the actor's pending uploads to link (with those in Description).
	AttachmentIDs      []uuid.UUID
	Title, Description string
	Priority           int
	DueDate            *time.Time
	SortOrder          *float64
}

// Create adds an issue with the project's next number.
func (s *Service) Create(ctx context.Context, actor account.User, in CreateInput) (Issue, error) {
	title, err := validTitle(in.Title)
	if err != nil {
		return Issue{}, err
	}
	if err := validDescription(in.Description); err != nil {
		return Issue{}, err
	}
	if err := validPriority(in.Priority); err != nil {
		return Issue{}, err
	}
	if in.ProjectID == nil && in.ParentID == nil {
		return Issue{}, kit.Input("projectId", kit.ReasonRequired, "choose a project")
	}
	if in.NoMilestone && in.MilestoneID != nil {
		return Issue{}, kit.Input("milestoneId", kit.ReasonNotAllowed, "a milestone and no milestone at once")
	}
	v := access.Of(actor)
	var out Issue
	err = s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		var projectID uuid.UUID
		if in.ProjectID != nil {
			projectID = *in.ProjectID
		}
		if in.ParentID != nil {
			parent, err := liveIssue(ctx, tx, v, *in.ParentID, "parentId")
			if err != nil {
				return err
			}
			if in.ProjectID != nil && parent.ProjectID != projectID {
				return kit.Input("parentId", kit.ReasonWrongProject, "parent belongs to another project")
			}
			projectID = parent.ProjectID
		}
		p, err := s.lockProject(ctx, tx, v, projectID)
		if err != nil {
			return err
		}
		milestoneID := in.MilestoneID
		if in.ParentID != nil {
			// Re-check under the project lock: the parent may have moved or gone.
			parent, err := liveIssue(ctx, tx, v, *in.ParentID, "parentId")
			if err != nil {
				return err
			}
			if parent.ProjectID != projectID {
				return kit.Input("parentId", kit.ReasonWrongProject, "parent belongs to another project")
			}
			if milestoneID == nil && !in.NoMilestone {
				milestoneID = parent.MilestoneID
			}
		}
		if err := checkMilestone(ctx, tx, v, projectID, milestoneID); err != nil {
			return err
		}
		st, err := stateFor(ctx, tx, v, projectID, in.StateID)
		if err != nil {
			return err
		}
		if err := checkAssignee(ctx, tx, projectID, in.AssigneeID); err != nil {
			return err
		}
		number, err := tx.NextIssueNumber(ctx, projectID)
		if err != nil {
			return fmt.Errorf("next issue number: %w", err)
		}
		var sortOrder float64
		if in.SortOrder != nil {
			sortOrder = *in.SortOrder
		} else if sortOrder, err = tx.MinSortOrder(ctx, projectID); err != nil {
			return fmt.Errorf("min sort order: %w", err)
		}
		now := s.now()
		completed, canceled := project.CompletionTimes("", project.StateType(st.Type), nil, nil, now)
		row, err := tx.CreateIssue(ctx, q.CreateIssueParams{
			ProjectID: projectID, Number: number, Title: title, Description: in.Description, StateID: st.ID,
			Priority: int16(in.Priority), AssigneeID: in.AssigneeID, CreatorID: actor.ID, ParentID: in.ParentID,
			DueDate: dateOnly(in.DueDate), SortOrder: sortOrder, Now: now, CompletedAt: completed, CanceledAt: canceled,
			MilestoneID: milestoneID,
		})
		if err != nil {
			return fmt.Errorf("create issue: %w", err)
		}
		if err := tx.InsertIssueNumber(ctx, q.InsertIssueNumberParams{ProjectID: projectID, Number: number, IssueID: row.ID}); err != nil {
			return fmt.Errorf("issue number: %w", err)
		}
		labelIDs, err := createLabels(ctx, tx, in.LabelIDs)
		if err != nil {
			return err
		}
		if err := writeLabels(ctx, tx, row.ID, labelIDs); err != nil {
			return err
		}
		out = toIssue(row, p.Key)
		out.LabelIDs = labelIDs
		if err := audit.Record(ctx, tx, CreatedEvent(row, p.Key, labelIDs, &actor.ID)); err != nil {
			return err
		}
		if err := s.emit(ctx, ptx, event.Change{
			Resource: event.Issue, Action: event.Create, EntityID: out.ID, ProjectIDs: []uuid.UUID{projectID},
			ActorID: actor.ID, At: now,
		}); err != nil {
			return err
		}
		return s.link(ctx, tx, actor, out.ID, in.AttachmentIDs, in.Description)
	})
	if err != nil {
		return Issue{}, err
	}
	return out, nil
}

var identifierRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{0,6})-([1-9][0-9]{0,9})$`)

// Get finds a live issue by UUID or identifier (KEY-N, also former keys and
// numbers). An issue of a project the context's viewer cannot see is not found.
func (s *Service) Get(ctx context.Context, ref string) (Issue, error) {
	v := access.From(ctx)
	ref = strings.TrimSpace(ref)
	if id, err := uuid.Parse(ref); err == nil {
		row, err := getIssue(ctx, s.q, v, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return Issue{}, errNotFound
		}
		if err != nil {
			return Issue{}, fmt.Errorf("get issue: %w", err)
		}
		return s.withLabels(ctx, toIssue(row.Issue, row.ProjectKey))
	}
	m := identifierRe.FindStringSubmatch(ref)
	if m == nil {
		return Issue{}, errNotFound
	}
	n, err := strconv.ParseInt(m[2], 10, 32)
	if err != nil {
		return Issue{}, errNotFound
	}
	row, err := s.q.GetIssueByIdentifier(ctx, q.GetIssueByIdentifierParams{
		Key: strings.ToUpper(m[1]), Number: int32(n), Viewer: v.User, SeesAll: v.All,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Issue{}, errNotFound
	}
	if err != nil {
		return Issue{}, fmt.Errorf("get issue: %w", err)
	}
	return s.withLabels(ctx, toIssue(row.Issue, row.ProjectKey))
}

func (s *Service) withLabels(ctx context.Context, i Issue) (Issue, error) {
	m, err := issueLabelIDs(ctx, s.q, []uuid.UUID{i.ID})
	if err != nil {
		return Issue{}, err
	}
	i.LabelIDs = m[i.ID]
	return i, nil
}

// ByIDs loads live issues in the order of ids; missing ones and those of
// projects the context's viewer cannot see are omitted.
func (s *Service) ByIDs(ctx context.Context, ids []uuid.UUID) ([]Issue, error) {
	v := access.From(ctx)
	rows, err := s.q.ListIssuesByIDs(ctx, q.ListIssuesByIDsParams{Ids: ids, Viewer: v.User, SeesAll: v.All})
	if err != nil {
		return nil, fmt.Errorf("issues by ids: %w", err)
	}
	byID := make(map[uuid.UUID]Issue, len(rows))
	for _, r := range rows {
		byID[r.Issue.ID] = toIssue(r.Issue, r.ProjectKey)
	}
	out := make([]Issue, 0, len(ids))
	for _, id := range ids {
		if i, ok := byID[id]; ok {
			out = append(out, i)
		}
	}
	return out, nil
}

// Patch edits an issue: nil pointers keep values; Opt fields can be cleared.
type Patch struct {
	Title, Description *string
	StateID            *uuid.UUID
	Priority           *int
	AssigneeID         kit.Opt[uuid.UUID]
	DueDate            kit.Opt[time.Time]
	ParentID           kit.Opt[uuid.UUID]
	MilestoneID        kit.Opt[uuid.UUID]
	SortOrder          *float64
	// LabelIDs replaces the labels; otherwise AddLabelIDs and RemoveLabelIDs patch them.
	LabelIDs                    *[]uuid.UUID
	AddLabelIDs, RemoveLabelIDs []uuid.UUID
}

func (p Patch) touchesLabels() bool {
	return p.LabelIDs != nil || len(p.AddLabelIDs) > 0 || len(p.RemoveLabelIDs) > 0
}

// Update applies a patch; an unchanged issue records nothing and keeps updatedAt.
func (s *Service) Update(ctx context.Context, actor account.User, id uuid.UUID, p Patch) (Issue, error) {
	var title *string
	if p.Title != nil {
		t, err := validTitle(*p.Title)
		if err != nil {
			return Issue{}, err
		}
		title = &t
	}
	if p.Description != nil {
		if err := validDescription(*p.Description); err != nil {
			return Issue{}, err
		}
	}
	if p.Priority != nil {
		if err := validPriority(*p.Priority); err != nil {
			return Issue{}, err
		}
	}
	v := access.Of(actor)
	var out Issue
	err := s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		cur, err := s.lockIssue(ctx, tx, v, id)
		if err != nil {
			return err
		}
		labelsNow, err := issueLabelIDs(ctx, tx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		cur.LabelIDs = labelsNow[id]
		now := s.now()
		next := cur
		if p.touchesLabels() {
			var set []uuid.UUID
			if p.LabelIDs != nil {
				set = *p.LabelIDs
			}
			refs := slices.Concat(cur.LabelIDs, set, p.AddLabelIDs)
			labels, err := lockLabels(ctx, tx, refs)
			if err != nil {
				return err
			}
			next.LabelIDs, err = resolveLabels(cur.LabelIDs, set, p.AddLabelIDs, p.RemoveLabelIDs, labels, p.LabelIDs != nil)
			if err != nil {
				return err
			}
		}
		if title != nil {
			next.Title = *title
		}
		if p.Description != nil {
			next.Description = *p.Description
		}
		if p.Priority != nil {
			next.Priority = *p.Priority
		}
		if p.SortOrder != nil {
			next.SortOrder = *p.SortOrder
		}
		if p.StateID != nil && *p.StateID != cur.StateID {
			st, err := stateFor(ctx, tx, v, cur.ProjectID, p.StateID)
			if err != nil {
				return err
			}
			old, err := tx.GetState(ctx, cur.StateID)
			if err != nil {
				return fmt.Errorf("get state: %w", err)
			}
			next.StateID = st.ID
			next.CompletedAt, next.CanceledAt = project.CompletionTimes(
				project.StateType(old.Type), project.StateType(st.Type), cur.CompletedAt, cur.CanceledAt, now)
		}
		if p.AssigneeID.Set {
			if err := checkAssignee(ctx, tx, cur.ProjectID, p.AssigneeID.Value); err != nil {
				return err
			}
			next.AssigneeID = p.AssigneeID.Value
		}
		if p.DueDate.Set {
			next.DueDate = dateOnly(p.DueDate.Value)
		}
		if p.ParentID.Set {
			if err := checkParent(ctx, tx, v, cur, p.ParentID.Value); err != nil {
				return err
			}
			next.ParentID = p.ParentID.Value
		}
		if p.MilestoneID.Set {
			if err := checkMilestone(ctx, tx, v, cur.ProjectID, p.MilestoneID.Value); err != nil {
				return err
			}
			next.MilestoneID = p.MilestoneID.Value
		}
		changes := audit.Diff(snapshot(cur), snapshot(next))
		if len(changes) == 0 {
			out = cur
			return nil
		}
		row, err := tx.UpdateIssue(ctx, q.UpdateIssueParams{
			ID: id, Title: next.Title, Description: next.Description, StateID: next.StateID,
			Priority: int16(next.Priority), AssigneeID: next.AssigneeID, ParentID: next.ParentID,
			DueDate: next.DueDate, SortOrder: next.SortOrder, CompletedAt: next.CompletedAt,
			CanceledAt: next.CanceledAt, MilestoneID: next.MilestoneID, Now: now,
		})
		if err != nil {
			return fmt.Errorf("update issue: %w", err)
		}
		if !slices.Equal(cur.LabelIDs, next.LabelIDs) {
			if err := writeLabels(ctx, tx, id, next.LabelIDs); err != nil {
				return err
			}
		}
		out = next
		out.UpdatedAt = row.UpdatedAt
		if err := record(ctx, tx, actor, out, "update", changes, now); err != nil {
			return err
		}
		if err := s.emit(ctx, ptx, event.Change{
			Resource: event.Issue, Action: event.Update, EntityID: id, ProjectIDs: []uuid.UUID{cur.ProjectID},
			ActorID: actor.ID, At: now, Diff: changes, PrevUpdatedAt: cur.UpdatedAt,
		}); err != nil {
			return err
		}
		if next.Description != cur.Description {
			return s.link(ctx, tx, actor, id, nil, next.Description)
		}
		return nil
	})
	if err != nil {
		return Issue{}, err
	}
	return out, nil
}

// checkParent validates a new parent for cur (called under cur's project lock,
// so concurrent parent changes in the project are serialized). A parent v
// cannot see reads as missing.
func checkParent(ctx context.Context, tx *q.Queries, v access.Viewer, cur Issue, parentID *uuid.UUID) error {
	if parentID == nil {
		return nil
	}
	cycle := kit.Input("parentId", kit.ReasonCycle, "would create a cycle")
	if *parentID == cur.ID {
		return cycle
	}
	parent, err := liveIssue(ctx, tx, v, *parentID, "parentId")
	if err != nil {
		return err
	}
	if parent.ProjectID != cur.ProjectID {
		return kit.Input("parentId", kit.ReasonWrongProject, "parent belongs to another project")
	}
	ancestors, err := tx.IssueAncestorIDs(ctx, parent.ID)
	if err != nil {
		return fmt.Errorf("issue ancestors: %w", err)
	}
	if slices.Contains(ancestors, cur.ID) {
		return cycle
	}
	return nil
}

// Delete soft-deletes an issue; its children become top-level issues.
func (s *Service) Delete(ctx context.Context, actor account.User, id uuid.UUID) error {
	return s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		cur, err := s.lockIssue(ctx, tx, access.Of(actor), id)
		if err != nil {
			return err
		}
		now := s.now()
		if err := tx.SoftDeleteIssue(ctx, q.SoftDeleteIssueParams{ID: id, Now: &now}); err != nil {
			return fmt.Errorf("delete issue: %w", err)
		}
		children, err := tx.DetachChildren(ctx, q.DetachChildrenParams{ParentID: &id, Now: now})
		if err != nil {
			return fmt.Errorf("detach children: %w", err)
		}
		for _, c := range children {
			changes := map[string]audit.Change{"parentId": {From: id, To: nil}}
			if err := record(ctx, tx, actor, Issue{ID: c.ID, ProjectID: cur.ProjectID}, "update", changes, now); err != nil {
				return err
			}
			if err := s.emit(ctx, ptx, event.Change{
				Resource: event.Issue, Action: event.Update, EntityID: c.ID, ProjectIDs: []uuid.UUID{cur.ProjectID},
				ActorID: actor.ID, At: now, Diff: changes, PrevUpdatedAt: c.OldUpdatedAt,
			}); err != nil {
				return err
			}
		}
		if err := record(ctx, tx, actor, cur, "delete", nil, now); err != nil {
			return err
		}
		return s.emit(ctx, ptx, event.Change{
			Resource: event.Issue, Action: event.Remove, EntityID: id, ProjectIDs: []uuid.UUID{cur.ProjectID},
			ActorID: actor.ID, At: now,
		})
	})
}
