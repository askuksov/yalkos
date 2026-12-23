package notification

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Kind is what a notification is about.
type Kind string

// Kinds.
const (
	KindAssigned   Kind = "assigned"
	KindUnassigned Kind = "unassigned"
	KindMentioned  Kind = "mentioned"
	KindComment    Kind = "comment"
	KindState      Kind = "state"
	KindDueSoon    Kind = "due_soon"
	KindOverdue    Kind = "overdue"
)

// Category groups kinds for the per-person settings.
type Category string

// Categories.
const (
	CategoryAssignments Category = "assignments"
	CategoryMentions    Category = "mentions"
	CategoryComments    Category = "comments"
	CategoryStates      Category = "states"
	CategoryDueDates    Category = "due_dates"
)

// CategoryOf returns the category a kind belongs to.
func CategoryOf(k Kind) Category {
	switch k {
	case KindAssigned, KindUnassigned:
		return CategoryAssignments
	case KindMentioned:
		return CategoryMentions
	case KindComment:
		return CategoryComments
	case KindState:
		return CategoryStates
	default:
		return CategoryDueDates
	}
}

// Target is where a notification can go: the inbox, email or one of the
// person's channels, named by its id.
type Target string

// Targets other than channels.
const (
	TargetInbox Target = "inbox"
	TargetEmail Target = "email"
)

// BatchScheduler makes sure a batch that hands a person's new notifications
// to email and channels exists, in the caller's transaction.
type BatchScheduler interface {
	Schedule(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error
}

// Options configure a Service.
type Options struct {
	Now func() time.Time
	// Live, when set, tells the recipients' open pages about new notifications.
	Live live.Publisher
	// Batch, when set, is asked for a batch whenever a notification has
	// somewhere to go besides the inbox.
	Batch BatchScheduler
	// EmailEnabled reports whether email can be sent; nil means it cannot.
	EmailEnabled func() bool
	// Channels sends to the people's channels: the test send of a channel,
	// and later the batches. Without it channels can be kept but not tried.
	Channels ChannelSender
	// AllowPrivate lets channels point at private and loopback addresses.
	AllowPrivate bool
	// BaseURL is the public address of the app, without a trailing slash;
	// links in channel messages are built from it.
	BaseURL string
	// TelegramBot is the username of the instance's Telegram bot, which the
	// links that connect a chat open; empty when there is no bot.
	TelegramBot string
	// Telegram sets the waits of the bot's poller; the zero value is the default.
	Telegram TelegramTiming
	// Logger records what deliveries skip or cannot record; slog.Default
	// when nil.
	Logger *slog.Logger
}

// Service decides who is notified about what and stores the notifications.
// It also batches them per person and delivers the batches by email and to
// the person's channels.
type Service struct {
	pool *pgxpool.Pool
	q    *q.Queries
	opts Options
	// queue holds the batch and channel jobs; mailer queues the emails.
	queue  Inserter
	mailer Mailer
	// afterLoad, when set, runs in a batch between loading the
	// notifications and committing (tests).
	afterLoad func()
	// afterDueList, when set, runs in CheckDue between listing the issues and
	// handling them (tests).
	afterDueList func()
	// completeJob completes a batch's job in the batch's last transaction.
	completeJob func(ctx context.Context, tx pgx.Tx, job *river.Job[BatchArgs]) error
}

// New creates a Service.
func New(pool *pgxpool.Pool, o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.EmailEnabled == nil {
		o.EmailEnabled = func() bool { return false }
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Service{pool: pool, q: q.New(pool), opts: o, completeJob: completeJob}
}

// SetLive connects live updates.
func (s *Service) SetLive(p live.Publisher) { s.opts.Live = p }

// SetBatch connects the batches that deliver by email and channels.
func (s *Service) SetBatch(b BatchScheduler) { s.opts.Batch = b }

// SetQueue sets the job queue of batches and channel sends (the queue's
// workers need the service first).
func (s *Service) SetQueue(i Inserter) { s.queue = i }

// SetEmail sets where notification emails are queued. Without it, or while
// it is not enabled, batches send no email.
func (s *Service) SetEmail(m Mailer) { s.mailer = m }

// completeJob is River's completion of a job in a transaction.
func completeJob(ctx context.Context, tx pgx.Tx, job *river.Job[BatchArgs]) error {
	_, err := river.JobCompleteTx[*riverpgxv5.Driver](ctx, tx, job)
	return err
}
