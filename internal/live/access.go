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

// affects tells whether user must reload because of c: whether a project
// known before became visible or hidden to them, or one they saw is gone. A
// project new in c.cur needs no reload, its own create event tells of it. A
// gone project does: its removal events reached its members only if the hub
// judged them before reading c, which a read in between (for an earlier
// event) can prevent.
func (c *accessChange) affects(user uuid.UUID) bool {
	if c.all {
		return true
	}
	changed := func(p uuid.UUID) bool {
		before := c.old.CanSee(user, p)
		if !c.cur.Has(p) {
			return before && !c.cur.CanSee(user, p)
		}
		return before != c.cur.CanSee(user, p)
	}
	for p := range c.old.Private {
		if changed(p) {
			return true
		}
	}
	for p := range c.old.Workspace {
		if changed(p) {
			return true
		}
	}
	return false
}

// view returns env as user may receive it, and false when user must not get
// it at all: an event meant for someone else, an access event, or one whose
// projects are all hidden from user; a project the hub does not know is
// hidden from all but the Owner and Admins. When only some of its projects
// are hidden, the copy names the others only. While the hub is blind, events
// of projects go to no one: even who is an Admin may have changed.
// h.mu must be held.
func (h *Hub) view(user uuid.UUID, env Envelope) (Envelope, bool) {
	e := env.Event
	if !e.forUser(user) || e.Kind == KindAccess {
		return env, false
	}
	if h.blind && len(e.ProjectIDs) > 0 {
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
