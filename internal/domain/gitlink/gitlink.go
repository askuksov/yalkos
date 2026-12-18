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
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/ratelimit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Inserter queues jobs inside a transaction (a River client).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Options configure the service. Now is the clock (time.Now when nil);
// BaseURL is the public URL of the app; Queue runs the processing of received
// events (needed by Receive and Reprocess). EventsPerHour caps the verified
// events a connection may send (3600 when 0); RejectedPerHour caps how many
// requests with a wrong signature reach its event log (60 when 0); PingsPerHour
// caps the verified pings it may send (60 when 0). The three budgets are apart,
// so forged requests and pings cannot use up the genuine one. A fourth, fixed
// budget of one per hour keeps the event log note about dropped events.
type Options struct {
	Now             func() time.Time
	BaseURL         string
	Queue           Inserter
	EventsPerHour   int
	RejectedPerHour int
	PingsPerHour    int
}

// Service holds git connections and their links.
type Service struct {
	pool     *pgxpool.Pool
	q        *q.Queries
	opts     Options
	finder   *Finder
	events   *ratelimit.Limiter
	rejected *ratelimit.Limiter
	pings    *ratelimit.Limiter
	limited  *ratelimit.Limiter
	live     live.Publisher
}

// New builds the service.
func New(pool *pgxpool.Pool, o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	o.BaseURL = strings.TrimSuffix(o.BaseURL, "/")
	if o.EventsPerHour <= 0 {
		o.EventsPerHour = 3600
	}
	if o.RejectedPerHour <= 0 {
		o.RejectedPerHour = 60
	}
	if o.PingsPerHour <= 0 {
		o.PingsPerHour = 60
	}
	return &Service{
		pool: pool, q: q.New(pool), opts: o, finder: NewFinder(o.BaseURL),
		events: ratelimit.New(o.EventsPerHour, o.Now), rejected: ratelimit.New(o.RejectedPerHour, o.Now),
		pings:   ratelimit.New(o.PingsPerHour, o.Now),
		limited: ratelimit.New(1, o.Now),
	}
}

// SetQueue sets the job queue after construction (the queue's worker needs the
// service first).
func (s *Service) SetQueue(queue Inserter) { s.opts.Queue = queue }

// SetLive sends a live event to p for every issue and milestone whose git
// objects an applied event changes, inside the apply's transaction; nil (the
// default) sends nothing.
func (s *Service) SetLive(p live.Publisher) { s.live = p }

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
