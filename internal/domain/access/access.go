// Package access holds the one rule for who can see a project and the viewer
// that read paths apply it for.
//
// A user can see a project when the project is a workspace project, the user
// is the Owner or an Admin, or the user is a member of the project. The SQL
// functions can_see_project (one row) and visible_project_ids (lists) state
// the same rule for queries; Snapshot states it in memory. A test keeps them
// in agreement.
package access

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Viewer is who a read is done for. The zero value is a user with no
// memberships and no admin rights: it sees workspace projects only. All is
// true for the Owner, Admins and System: they see every project.
type Viewer = kit.Viewer

// System sees every project; for paths that act for the workspace, not a user.
var System = Viewer{All: true}

// Of returns the viewer for u.
func Of(u account.User) Viewer { return Viewer{User: u.ID, All: u.IsAdmin()} }

// WithViewer returns ctx carrying v.
func WithViewer(ctx context.Context, v Viewer) context.Context { return kit.WithViewer(ctx, v) }

// From returns the viewer in ctx, or the zero Viewer when there is none.
func From(ctx context.Context) Viewer { return kit.ViewerFrom(ctx) }

// Visibility is who a project is shown to.
type Visibility string

// Visibilities.
const (
	Workspace Visibility = "workspace"
	Private   Visibility = "private"
)

// Valid reports whether v names a visibility.
func Valid(v string) bool {
	switch Visibility(v) {
	case Workspace, Private:
		return true
	}
	return false
}

// rule is the Go form of can_see_project.
func rule(seesAll, workspace, member bool) bool { return seesAll || workspace || member }

// Check returns kit.NotFoundError{Entity: "Project"} when the project does
// not exist or v cannot see it: a hidden project reads as a missing one.
func Check(ctx context.Context, db *q.Queries, v Viewer, projectID uuid.UUID) error {
	ok, err := db.CanSeeProject(ctx, q.CanSeeProjectParams{ID: projectID, Viewer: v.User, SeesAll: v.All})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !ok) {
		return kit.NotFoundError{Entity: "Project"}
	}
	return err
}

// VisibleSet returns the projects of projectIDs that v can see; missing and
// hidden projects are absent. It goes through visible_project_ids, the set
// form of the rule.
func VisibleSet(ctx context.Context, db *q.Queries, v Viewer, projectIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	ids, err := db.VisibleProjectIDs(ctx, q.VisibleProjectIDsParams{Ids: projectIDs, Viewer: v.User, SeesAll: v.All})
	if err != nil {
		return nil, err
	}
	set := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set, nil
}

// UsersWhoCanSee answers for every user in users whether they can see the
// project, by their role and membership; a missing project is seen by no one.
func UsersWhoCanSee(ctx context.Context, db *q.Queries, projectID uuid.UUID, users []uuid.UUID) (map[uuid.UUID]bool, error) {
	ids, err := db.UsersWhoCanSeeProject(ctx, q.UsersWhoCanSeeProjectParams{ProjectID: projectID, UserIds: users})
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(users))
	for _, u := range users {
		out[u] = false
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// Snapshot is the rule's data in memory, for callers that check many
// (user, project) pairs without a query each.
type Snapshot struct {
	// Workspace holds the workspace projects.
	Workspace map[uuid.UUID]bool
	// Private maps each private project to its members.
	Private map[uuid.UUID]map[uuid.UUID]bool
	// Admins holds the Owner and the Admins.
	Admins map[uuid.UUID]bool
}

// LoadSnapshot reads every project with its visibility, the members of the
// private ones and the admins.
func LoadSnapshot(ctx context.Context, db *q.Queries) (Snapshot, error) {
	rows, err := db.ProjectAccess(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	admins, err := db.AdminUserIDs(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{
		Workspace: map[uuid.UUID]bool{}, Private: map[uuid.UUID]map[uuid.UUID]bool{},
		Admins: make(map[uuid.UUID]bool, len(admins)),
	}
	for _, r := range rows {
		if Visibility(r.Visibility) == Workspace {
			s.Workspace[r.ProjectID] = true
			continue
		}
		m := s.Private[r.ProjectID]
		if m == nil {
			m = map[uuid.UUID]bool{}
			s.Private[r.ProjectID] = m
		}
		if r.UserID != nil {
			m[*r.UserID] = true
		}
	}
	for _, id := range admins {
		s.Admins[id] = true
	}
	return s, nil
}

// CanSee reports whether user can see the project. A project the snapshot
// does not know (deleted, or created after it was read) is seen by the Owner
// and Admins only.
func (s Snapshot) CanSee(user uuid.UUID, projectID uuid.UUID) bool {
	return rule(s.Admins[user], s.Workspace[projectID], s.Private[projectID][user])
}

// Has reports whether the snapshot knows the project.
func (s Snapshot) Has(projectID uuid.UUID) bool {
	_, private := s.Private[projectID]
	return private || s.Workspace[projectID]
}
