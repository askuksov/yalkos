// Package milestone implements milestones: named goals of one project whose
// status and progress follow their issues.
package milestone

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
)

const maxName = 100

// Milestone is a project's goal; Manual is nil while the status is automatic.
type Milestone struct {
	ID, ProjectID        uuid.UUID
	Name, Description    string
	TargetDate           *time.Time
	LeadID, CreatedBy    *uuid.UUID
	SortOrder            float64
	Manual               *Status
	CreatedAt, UpdatedAt time.Time
}

// Service holds milestone rules.
type Service struct {
	pool     *pgxpool.Pool
	q        *q.Queries
	projects *project.Service
	emitter  event.Emitter
	now      func() time.Time
}

// New builds the service; now is the clock.
func New(pool *pgxpool.Pool, projects *project.Service, now func() time.Time) *Service {
	return &Service{pool: pool, q: q.New(pool), projects: projects, now: now}
}

// Today is the server's current date for Overdue.
func (s *Service) Today() time.Time { return s.now().Local() }

// SetEmitter reports every milestone change, and the issues a milestone
// delete changes, to e inside the transaction that made it; nil (the default)
// reports nothing.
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

// inTxWith runs fn in a transaction that starts over on kit.ErrStartOver; fn
// gets the pgx.Tx for the emitter too.
func (s *Service) inTxWith(ctx context.Context, fn func(pgx.Tx, *q.Queries) error) error {
	return kit.InTxWith(ctx, s.pool, s.q, fn)
}

func toMilestone(m q.Milestone) Milestone {
	out := Milestone{
		ID: m.ID, ProjectID: m.ProjectID, Name: m.Name, Description: m.Description, TargetDate: m.TargetDate,
		LeadID: m.LeadID, CreatedBy: m.CreatedBy, SortOrder: m.SortOrder, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
	if m.StatusManual != nil {
		st := Status(*m.StatusManual)
		out.Manual = &st
	}
	return out
}

// snapshot is the audited view of a milestone (API field names).
func snapshot(m Milestone) map[string]any {
	var date any
	if m.TargetDate != nil {
		date = m.TargetDate.Format(time.DateOnly)
	}
	status := "automatic"
	if m.Manual != nil {
		status = string(*m.Manual)
	}
	return map[string]any{
		"name": m.Name, "description": m.Description, "targetDate": date, "leadId": m.LeadID, "status": status,
	}
}

// CreatedEvent is the history entry of a new milestone.
func CreatedEvent(m q.Milestone, actor *uuid.UUID) audit.Event {
	return audit.Event{
		EntityType: "milestone", Action: "create", EntityID: m.ID, ProjectID: &m.ProjectID, ActorID: actor,
		Changes: audit.Diff(nil, snapshot(toMilestone(m))), At: m.CreatedAt,
	}
}

func record(ctx context.Context, tx *q.Queries, actor account.User, m Milestone, action string, changes map[string]audit.Change, at time.Time) error {
	return audit.Record(ctx, tx, audit.Event{
		EntityType: "milestone", Action: action, EntityID: m.ID, ProjectID: &m.ProjectID, ActorID: &actor.ID,
		Changes: changes, At: at,
	})
}

var errNotFound = kit.NotFoundError{Entity: "Milestone"}

func nameTaken(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "milestones_name"
}

func takenErr() error { return kit.Input("name", kit.ReasonTaken, "a milestone with this name exists") }

// checkLead validates the lead of a milestone of projectID (nil is none): an
// active user who can see the project, the rule for issue assignees too.
func checkLead(ctx context.Context, tx *q.Queries, projectID uuid.UUID, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	u, err := tx.GetUserByID(ctx, *id)
	if errors.Is(err, pgx.ErrNoRows) {
		return kit.Input("leadId", kit.ReasonNotFound, "no such user")
	}
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if u.Disabled {
		return kit.Input("leadId", kit.ReasonNotAllowed, "user is disabled")
	}
	sees, err := access.UsersWhoCanSee(ctx, tx, projectID, []uuid.UUID{*id})
	if err != nil {
		return fmt.Errorf("lead access: %w", err)
	}
	if !sees[*id] {
		return kit.Input("leadId", kit.ReasonNotMember, "user is not a member of this private project")
	}
	return nil
}

// dateOnly keeps the calendar day of t at UTC midnight.
func dateOnly(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return &d
}

// lockProject locks a writable project; a missing one, or one v cannot see,
// is reported on projectId.
func (s *Service) lockProject(ctx context.Context, tx *q.Queries, v access.Viewer, id uuid.UUID) error {
	_, err := s.projects.LockWritable(ctx, tx, v, id)
	if errors.Is(err, kit.ErrNotFound) {
		return kit.Input("projectId", kit.ReasonNotFound, "no such project")
	}
	return err
}

// lock locks the milestone's project (writable), then the milestone row; a
// milestone of a project v cannot see is not found.
func (s *Service) lock(ctx context.Context, tx *q.Queries, v access.Viewer, id uuid.UUID) (Milestone, error) {
	m, err := tx.GetMilestone(ctx, q.GetMilestoneParams{ID: id, Viewer: v.User, SeesAll: v.All})
	if errors.Is(err, pgx.ErrNoRows) {
		return Milestone{}, errNotFound
	}
	if err != nil {
		return Milestone{}, fmt.Errorf("get milestone: %w", err)
	}
	if _, err := s.projects.LockWritable(ctx, tx, v, m.ProjectID); errors.Is(err, kit.ErrNotFound) {
		return Milestone{}, errNotFound
	} else if err != nil {
		return Milestone{}, err
	}
	// Milestones never change project, so the row read under the project lock is current.
	m, err = tx.GetMilestoneForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Milestone{}, errNotFound
	}
	if err != nil {
		return Milestone{}, fmt.Errorf("lock milestone: %w", err)
	}
	return toMilestone(m), nil
}

// CreateInput is the new milestone form.
type CreateInput struct {
	Name, Description string
	TargetDate        *time.Time
	LeadID            *uuid.UUID
}

// Create adds a milestone at the bottom of the project's list.
func (s *Service) Create(ctx context.Context, actor account.User, projectID uuid.UUID, in CreateInput) (Milestone, error) {
	name, err := project.Text("name", in.Name, maxName)
	if err != nil {
		return Milestone{}, err
	}
	if err := project.Description("description", in.Description); err != nil {
		return Milestone{}, err
	}
	var out Milestone
	err = s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		if err := s.lockProject(ctx, tx, access.Of(actor), projectID); err != nil {
			return err
		}
		if err := checkLead(ctx, tx, projectID, in.LeadID); err != nil {
			return err
		}
		now := s.now()
		row, err := tx.CreateMilestone(ctx, q.CreateMilestoneParams{
			ProjectID: projectID, Name: name, Description: in.Description, TargetDate: dateOnly(in.TargetDate),
			LeadID: in.LeadID, CreatedBy: &actor.ID, Now: now,
		})
		if nameTaken(err) {
			return takenErr()
		}
		if err != nil {
			return fmt.Errorf("create milestone: %w", err)
		}
		out = toMilestone(row)
		if err := audit.Record(ctx, tx, CreatedEvent(row, &actor.ID)); err != nil {
			return err
		}
		return s.emit(ctx, ptx, event.Change{
			Resource: event.Milestone, Action: event.Create, EntityID: out.ID, ProjectIDs: []uuid.UUID{projectID},
			ActorID: actor.ID, At: now,
		})
	})
	if err != nil {
		return Milestone{}, err
	}
	return out, nil
}

// Patch edits a milestone; Status set with a nil value returns to automatic.
type Patch struct {
	Name, Description *string
	TargetDate        kit.Opt[time.Time]
	LeadID            kit.Opt[uuid.UUID]
	Status            kit.Opt[Status]
}

// Update applies a patch; an unchanged milestone records nothing.
func (s *Service) Update(ctx context.Context, actor account.User, id uuid.UUID, p Patch) (Milestone, error) {
	var name *string
	if p.Name != nil {
		n, err := project.Text("name", *p.Name, maxName)
		if err != nil {
			return Milestone{}, err
		}
		name = &n
	}
	if p.Description != nil {
		if err := project.Description("description", *p.Description); err != nil {
			return Milestone{}, err
		}
	}
	if p.Status.Set && p.Status.Value != nil && !p.Status.Value.valid() {
		return Milestone{}, kit.Input("status", kit.ReasonInvalidFormat, "unknown status")
	}
	var out Milestone
	err := s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		cur, err := s.lock(ctx, tx, access.Of(actor), id)
		if err != nil {
			return err
		}
		next := cur
		if name != nil {
			next.Name = *name
		}
		if p.Description != nil {
			next.Description = *p.Description
		}
		if p.TargetDate.Set {
			next.TargetDate = dateOnly(p.TargetDate.Value)
		}
		if p.LeadID.Set {
			if err := checkLead(ctx, tx, cur.ProjectID, p.LeadID.Value); err != nil {
				return err
			}
			next.LeadID = p.LeadID.Value
		}
		if p.Status.Set {
			next.Manual = p.Status.Value
		}
		changes := audit.Diff(snapshot(cur), snapshot(next))
		if len(changes) == 0 {
			out = cur
			return nil
		}
		var manual *string
		if next.Manual != nil {
			v := string(*next.Manual)
			manual = &v
		}
		now := s.now()
		row, err := tx.UpdateMilestone(ctx, q.UpdateMilestoneParams{
			ID: id, Name: next.Name, Description: next.Description, TargetDate: next.TargetDate,
			LeadID: next.LeadID, StatusManual: manual, Now: now,
		})
		if nameTaken(err) {
			return takenErr()
		}
		if err != nil {
			return fmt.Errorf("update milestone: %w", err)
		}
		out = toMilestone(row)
		if err := record(ctx, tx, actor, out, "update", changes, now); err != nil {
			return err
		}
		return s.emit(ctx, ptx, event.Change{
			Resource: event.Milestone, Action: event.Update, EntityID: id, ProjectIDs: []uuid.UUID{cur.ProjectID},
			ActorID: actor.ID, At: now, Diff: changes, PrevUpdatedAt: cur.UpdatedAt,
		})
	})
	if err != nil {
		return Milestone{}, err
	}
	return out, nil
}

// Reorder sets the manual order; ids must be exactly the project's milestones.
// A milestone whose position changed gets a new updated_at.
func (s *Service) Reorder(ctx context.Context, actor account.User, projectID uuid.UUID, ids []uuid.UUID) error {
	return s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		if err := s.lockProject(ctx, tx, access.Of(actor), projectID); err != nil {
			return err
		}
		// lockProject has checked the project for the actor.
		rows, err := tx.ListProjectMilestones(ctx, q.ListProjectMilestonesParams{ProjectID: projectID, SeesAll: true})
		if err != nil {
			return fmt.Errorf("list milestones: %w", err)
		}
		have := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			have = append(have, r.ID)
		}
		want := slices.Clone(ids)
		cmp := func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }
		slices.SortFunc(have, cmp)
		slices.SortFunc(want, cmp)
		if !slices.Equal(have, want) {
			return kit.Input("milestoneIds", kit.ReasonNotAllowed, "list every milestone of the project exactly once")
		}
		now := s.now()
		for i, id := range ids {
			order := float64((i + 1) * 1000)
			// The project lock keeps the rows read above current.
			if n := slices.IndexFunc(rows, func(m q.Milestone) bool { return m.ID == id }); rows[n].SortOrder == order {
				continue
			}
			old, err := tx.SetMilestoneSortOrder(ctx, q.SetMilestoneSortOrderParams{ID: id, SortOrder: order, Now: now})
			if err != nil {
				return fmt.Errorf("set milestone order: %w", err)
			}
			if err := s.emit(ctx, ptx, event.Change{
				Resource: event.Milestone, Action: event.Update, EntityID: id, ProjectIDs: []uuid.UUID{projectID},
				ActorID: actor.ID, At: now, PrevUpdatedAt: old.OldUpdatedAt,
				Diff: map[string]audit.Change{"sortOrder": {From: old.OldSortOrder, To: order}},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Delete removes a milestone (creator, Owner or Admin); its issues lose it.
func (s *Service) Delete(ctx context.Context, actor account.User, id uuid.UUID) error {
	return s.inTxWith(ctx, func(ptx pgx.Tx, tx *q.Queries) error {
		cur, err := s.lock(ctx, tx, access.Of(actor), id)
		if err != nil {
			return err
		}
		if !actor.IsAdmin() && (cur.CreatedBy == nil || *cur.CreatedBy != actor.ID) {
			return kit.ErrForbidden
		}
		now := s.now()
		issues, err := tx.ClearIssuesMilestone(ctx, q.ClearIssuesMilestoneParams{MilestoneID: &id, Now: now})
		if err != nil {
			return fmt.Errorf("clear issues milestone: %w", err)
		}
		for _, i := range issues {
			changes := map[string]audit.Change{"milestoneId": {From: id, To: nil}}
			if err := audit.Record(ctx, tx, audit.Event{
				EntityType: "issue", Action: "update", EntityID: i.ID, ProjectID: &cur.ProjectID, ActorID: &actor.ID,
				Changes: changes, At: now,
			}); err != nil {
				return err
			}
			if err := s.emit(ctx, ptx, event.Change{
				Resource: event.Issue, Action: event.Update, EntityID: i.ID, ProjectIDs: []uuid.UUID{cur.ProjectID},
				ActorID: actor.ID, At: now, Diff: changes, PrevUpdatedAt: i.OldUpdatedAt,
			}); err != nil {
				return err
			}
		}
		// Reported before the milestone disappears.
		if err := s.emit(ctx, ptx, event.Change{
			Resource: event.Milestone, Action: event.Remove, EntityID: id, ProjectIDs: []uuid.UUID{cur.ProjectID},
			ActorID: actor.ID, At: now,
		}); err != nil {
			return err
		}
		if err := tx.DeleteMilestone(ctx, id); err != nil {
			return fmt.Errorf("delete milestone: %w", err)
		}
		return record(ctx, tx, actor, cur, "delete", nil, now)
	})
}

// Get finds a milestone by id; one of a project the context's viewer cannot
// see is not found.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Milestone, error) {
	v := access.From(ctx)
	m, err := s.q.GetMilestone(ctx, q.GetMilestoneParams{ID: id, Viewer: v.User, SeesAll: v.All})
	if errors.Is(err, pgx.ErrNoRows) {
		return Milestone{}, errNotFound
	}
	if err != nil {
		return Milestone{}, fmt.Errorf("get milestone: %w", err)
	}
	return toMilestone(m), nil
}

// ByIDs loads milestones in the order of ids; missing ones and those of
// projects the context's viewer cannot see are omitted.
func (s *Service) ByIDs(ctx context.Context, ids []uuid.UUID) ([]Milestone, error) {
	v := access.From(ctx)
	rows, err := s.q.ListMilestonesByIDs(ctx, q.ListMilestonesByIDsParams{Ids: ids, Viewer: v.User, SeesAll: v.All})
	if err != nil {
		return nil, fmt.Errorf("milestones by ids: %w", err)
	}
	byID := make(map[uuid.UUID]Milestone, len(rows))
	for _, r := range rows {
		byID[r.ID] = toMilestone(r)
	}
	out := make([]Milestone, 0, len(ids))
	for _, id := range ids {
		if m, ok := byID[id]; ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// ListAll returns the milestones of all projects the context's viewer can
// see, oldest first; those of archived projects only with
// includeArchivedProjects.
func (s *Service) ListAll(ctx context.Context, includeArchivedProjects bool) ([]Milestone, error) {
	v := access.From(ctx)
	rows, err := s.q.ListAllMilestones(ctx, q.ListAllMilestonesParams{
		IncludeArchived: includeArchivedProjects, Viewer: v.User, SeesAll: v.All,
	})
	if err != nil {
		return nil, fmt.Errorf("list all milestones: %w", err)
	}
	out := make([]Milestone, len(rows))
	for i, r := range rows {
		out[i] = toMilestone(r)
	}
	return out, nil
}

// List returns the project's milestones in manual order; without includeDone
// those whose status is done or canceled are left out. A project the
// context's viewer cannot see has none.
func (s *Service) List(ctx context.Context, projectID uuid.UUID, includeDone bool) ([]Milestone, error) {
	v := access.From(ctx)
	rows, err := s.q.ListProjectMilestones(ctx, q.ListProjectMilestonesParams{ProjectID: projectID, Viewer: v.User, SeesAll: v.All})
	if err != nil {
		return nil, fmt.Errorf("list milestones: %w", err)
	}
	out := make([]Milestone, 0, len(rows))
	for _, r := range rows {
		out = append(out, toMilestone(r))
	}
	if includeDone {
		return out, nil
	}
	return s.openOnly(ctx, out)
}

// ByProjects returns List of each project, keyed by project id, in one
// query plus one progress query without includeDone; a project without
// milestones, or one the context's viewer cannot see, has no key.
func (s *Service) ByProjects(ctx context.Context, projectIDs []uuid.UUID, includeDone bool) (map[uuid.UUID][]Milestone, error) {
	v := access.From(ctx)
	rows, err := s.q.ListMilestonesByProjects(ctx, q.ListMilestonesByProjectsParams{ProjectIds: projectIDs, Viewer: v.User, SeesAll: v.All})
	if err != nil {
		return nil, fmt.Errorf("milestones by projects: %w", err)
	}
	list := make([]Milestone, 0, len(rows))
	for _, r := range rows {
		list = append(list, toMilestone(r))
	}
	if !includeDone {
		if list, err = s.openOnly(ctx, list); err != nil {
			return nil, err
		}
	}
	out := make(map[uuid.UUID][]Milestone, len(projectIDs))
	for _, m := range list {
		out[m.ProjectID] = append(out[m.ProjectID], m)
	}
	return out, nil
}

// openOnly drops the milestones whose status is done or canceled, keeping
// the order; it reads the progress of all of them in one query.
func (s *Service) openOnly(ctx context.Context, list []Milestone) ([]Milestone, error) {
	ids := make([]uuid.UUID, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	prog, err := s.Progress(ctx, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(m Milestone) bool {
		st := m.Status(prog[m.ID])
		return st == Done || st == Canceled
	}), nil
}

// Progress counts the live issues of each milestone in one query; milestones
// without issues get a zero Progress. Missing milestones and those of
// projects the context's viewer cannot see have no key.
func (s *Service) Progress(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Progress, error) {
	v := access.From(ctx)
	rows, err := s.q.MilestoneProgress(ctx, q.MilestoneProgressParams{Ids: ids, Viewer: v.User, SeesAll: v.All})
	if err != nil {
		return nil, fmt.Errorf("milestone progress: %w", err)
	}
	out := make(map[uuid.UUID]Progress, len(rows))
	for _, r := range rows {
		out[r.MilestoneID] = Progress{Completed: int(r.Completed), Total: int(r.Total), Active: int(r.Active)}
	}
	return out, nil
}
