package live

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/store/q"
)

// NameSource gives the display names of users.
type NameSource interface {
	// Names returns the names of the users among ids that exist.
	Names(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error)
}

// nameTTL is how long names are kept before they are read again, so that a
// renamed user shows the new name within that time.
const nameTTL = 5 * time.Minute

// names reads names from the database and keeps them for nameTTL.
type names struct {
	db  *q.Queries
	now func() time.Time

	mu    sync.Mutex
	cache map[uuid.UUID]string // "" for users that do not exist
	since time.Time
}

// NewNames returns a NameSource that reads users through db and keeps what
// it has read for five minutes.
func NewNames(db *q.Queries) NameSource { return &names{db: db, now: time.Now} }

// Names implements NameSource.
func (n *names) Names(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if now := n.now(); n.cache == nil || now.Sub(n.since) >= nameTTL {
		n.cache, n.since = map[uuid.UUID]string{}, now
	}
	var missing []uuid.UUID
	for _, id := range ids {
		if _, ok := n.cache[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		rows, err := n.db.LiveUserNames(ctx, missing)
		if err != nil {
			return nil, fmt.Errorf("live: user names: %w", err)
		}
		for _, id := range missing {
			n.cache[id] = ""
		}
		for _, r := range rows {
			n.cache[r.ID] = r.Name
		}
	}
	out := make(map[uuid.UUID]string, len(ids))
	for _, id := range ids {
		if name := n.cache[id]; name != "" {
			out[id] = name
		}
	}
	return out, nil
}
