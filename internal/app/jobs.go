package app

import (
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/jobs"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
)

// jobWorkers are the River workers of every job kind.
type jobWorkers struct {
	delivery *delivery.Worker
	batch    *notification.BatchWorker
	channel  *notification.ChannelWorker
	git      *gitlink.Worker
	email    *email.Worker
}

// newJobClient builds the one River client that works every queue. River
// elects one leader per database, and only the leader rescues jobs left
// running by a killed process: a kind without a worker in the leader is
// discarded instead of retried, so no queue gets a client of its own. Email
// jobs always have their worker; their queue is worked only when workEmail
// is set.
func newJobClient(pool *pgxpool.Pool, w jobWorkers, workEmail, testOnly bool) (*river.Client[pgx.Tx], error) {
	s := jobs.New()
	if err := delivery.Register(s, w.delivery); err != nil {
		return nil, err
	}
	if err := notification.Register(s, w.batch, w.channel); err != nil {
		return nil, err
	}
	if err := gitlink.Register(s, w.git); err != nil {
		return nil, err
	}
	if err := email.Register(s, w.email, workEmail); err != nil {
		return nil, err
	}
	return s.Client(pool, testOnly)
}
