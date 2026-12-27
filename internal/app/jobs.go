package app

import (
	"log/slog"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/jobs"
	"github.com/askuksov/yalkos/internal/mail"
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

// NewInsertOnlyMailer builds the email service for a command that runs beside
// the server: it stores messages and their jobs, and the server's queue sends
// them. Its job client is never started. SMTP must be set up.
func NewInsertOnlyMailer(pool *pgxpool.Pool, cfg config.Config, logger *slog.Logger) (*email.Service, error) {
	mailer := newMailer(pool, cfg, cfg.BaseURL, logger)
	s := jobs.New()
	if err := email.Register(s, &email.Worker{Service: mailer}, false); err != nil {
		return nil, err
	}
	queue, err := s.Client(pool, false)
	if err != nil {
		return nil, err
	}
	mailer.SetQueue(queue)
	return mailer, nil
}

// newMailer builds the email service, without a queue. Without SMTP the sender
// stays a nil interface, so the service sees email as off.
func newMailer(pool *pgxpool.Pool, cfg config.Config, baseURL *url.URL, logger *slog.Logger) *email.Service {
	var sender mail.Sender
	if cfg.SMTP.Enabled() {
		sender = mail.NewSMTPSender(cfg.SMTP, baseURL.Hostname())
	}
	return email.New(pool, email.Options{
		Sender: sender, SMTP: cfg.SMTP, BaseURL: baseURL.String(), Now: time.Now, Logger: logger,
	})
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
