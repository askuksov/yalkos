// Package gitlink connects git hostings to Yalkos: admins register
// connections, the hostings send webhooks, and branches, commits and pull
// requests that mention issues, milestones or comments are linked to them.
package gitlink

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Inserter queues jobs inside a transaction (a River client).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Options configure the service. Now is the clock (time.Now when nil);
// BaseURL is the public URL of the app; Queue runs the processing of received
// events (needed by Receive and Reprocess).
type Options struct {
	Now     func() time.Time
	BaseURL string
	Queue   Inserter
}

// Service holds git connections and their links.
type Service struct {
	pool *pgxpool.Pool
	q    *q.Queries
	opts Options
}

// New builds the service.
func New(pool *pgxpool.Pool, o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	o.BaseURL = strings.TrimSuffix(o.BaseURL, "/")
	return &Service{pool: pool, q: q.New(pool), opts: o}
}

// SetQueue sets the job queue after construction (the queue's worker needs the
// service first).
func (s *Service) SetQueue(queue Inserter) { s.opts.Queue = queue }

var errNotFound = kit.NotFoundError{Entity: "GitConnection"}

func (s *Service) inTx(ctx context.Context, fn func(*q.Queries) error) error {
	return kit.InTx(ctx, s.pool, s.q, fn)
}

func authorize(actor account.User) error {
	if !actor.IsAdmin() {
		return kit.ErrForbidden
	}
	return nil
}
