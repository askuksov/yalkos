package live

import (
	"context"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/store/q"
)

// AccessSource gives the data of the rule for who can see a project: the
// private projects with their members, and the Owner and Admins.
type AccessSource interface {
	Snapshot(ctx context.Context) (access.Snapshot, error)
}

// NewAccess returns an AccessSource that reads through db.
func NewAccess(db *q.Queries) AccessSource { return dbAccess{db: db} }

type dbAccess struct{ db *q.Queries }

func (a dbAccess) Snapshot(ctx context.Context) (access.Snapshot, error) {
	return access.LoadSnapshot(ctx, a.db)
}

// accessChange is what an access event, or a reset from the database, did
// to the rule's data. It stays with the event in the ring, so that a stream
// resuming across it learns whether it has to reload.
type accessChange struct {
	// all is set when the change is not known (the data could not be read):
	// it counts for everyone.
	all      bool
	old, cur access.Snapshot
}

// affects tells whether user sees a different set of projects after c.
// Only projects private before or after can differ; any other project is a
// workspace project on both sides. A project missing on one side reads as a
// workspace project there, so creating or deleting a private project
// changes it for every user who is not its member or an admin.
func (c *accessChange) affects(user uuid.UUID) bool {
	if c.all {
		return true
	}
	for p := range c.old.Private {
		if c.old.CanSee(user, p) != c.cur.CanSee(user, p) {
			return true
		}
	}
	for p := range c.cur.Private {
		if _, seen := c.old.Private[p]; !seen && !c.cur.CanSee(user, p) {
			return true
		}
	}
	return false
}

// view returns env as user may receive it, and false when user must not get
// it at all: an event meant for someone else, an access event, or one whose
// projects are all hidden from user. When only some of its projects are
// hidden, the copy names the others only. While the hub is blind, events of
// projects go to the Owner and Admins only. h.mu must be held.
func (h *Hub) view(user uuid.UUID, env Envelope) (Envelope, bool) {
	e := env.Event
	if !e.forUser(user) || e.Kind == KindAccess {
		return env, false
	}
	if h.blind && len(e.ProjectIDs) > 0 && !h.snap.Admins[user] {
		return env, false
	}
	hidden := 0
	for _, p := range e.ProjectIDs {
		if !h.snap.CanSee(user, p) {
			hidden++
		}
	}
	switch {
	case hidden == 0:
		return env, true
	case hidden == len(e.ProjectIDs):
		return env, false
	}
	seen := make([]uuid.UUID, 0, len(e.ProjectIDs)-hidden)
	for _, p := range e.ProjectIDs {
		if h.snap.CanSee(user, p) {
			seen = append(seen, p)
		}
	}
	e.ProjectIDs = seen
	data, err := encode(e, env.ActorName)
	if err != nil {
		// Cannot happen: the event encoded with more ids.
		h.log.Error("live: encode event", "err", err)
		return env, false
	}
	env.Event, env.Data = e, data
	return env, true
}
