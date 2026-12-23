// Package app wires configuration, database, migrations and the HTTP server together.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/blob"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/attachment"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/comment"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/label"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/domain/timeline"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	_ "github.com/askuksov/yalkos/internal/githost/bitbucket" // registers the Bitbucket provider
	_ "github.com/askuksov/yalkos/internal/githost/forgejo"   // registers the Forgejo provider
	_ "github.com/askuksov/yalkos/internal/githost/github"    // registers the GitHub provider
	_ "github.com/askuksov/yalkos/internal/githost/gitlab"    // registers the GitLab provider
	"github.com/askuksov/yalkos/internal/graphql/linear"
	"github.com/askuksov/yalkos/internal/graphql/native"
	"github.com/askuksov/yalkos/internal/httpapi"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/mcpserver"
	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/notify/telegram"
	"github.com/askuksov/yalkos/internal/ratelimit"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
	"github.com/askuksov/yalkos/internal/webhook/linearpayload"
)

const (
	shutdownTimeout = 10 * time.Second
	// liveListenApp names the database connection that listens for live
	// events, so that it can be told apart from the pool's.
	liveListenApp = "yalkos-live-listen"
	// queueSoftStop is how long running deliveries get to finish at shutdown;
	// a hard stop follows, which cancels them for up to queueHardStop.
	// Recording an attempt's outcome may take up to 3 s more, and the pool
	// waits for it on close. The total stays inside the container's stop
	// grace period.
	queueSoftStop = 8 * time.Second
	queueHardStop = 2 * time.Second
)

// Run connects to the database, applies migrations and serves HTTP until ctx is done.
// onListen (optional) receives the actual listen address once the server accepts connections.
func Run(ctx context.Context, cfg config.Config, ui fs.FS, logger *slog.Logger, onListen func(addr string)) error {
	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	migrations := db.Migrations()
	if err := store.Migrate(ctx, pool, migrations); err != nil {
		return err
	}
	current, _, err := store.MigrationStatus(ctx, pool, migrations)
	if err != nil {
		return err
	}
	logger.Info("migrations applied", slog.Int64("version", current))

	baseURL := cfg.BaseURL
	if baseURL == nil {
		baseURL = &url.URL{Scheme: "http", Host: "localhost:8080"}
	}
	accounts := account.New(pool, time.Now, baseURL.String())
	accounts.SetLogger(logger)
	// Password reset requests finish their background work (bounded) before
	// the pool closes.
	defer accounts.WaitBackground()
	if err := accounts.RefreshSetupCode(ctx); err != nil {
		return err
	}
	if code := accounts.SetupCode(); code != "" {
		// One-time code: whoever opens this URL first claims the instance.
		logger.Warn("setup required", slog.String("url", baseURL.String()+"/setup?code="+code))
	}

	projects := project.New(pool, time.Now)
	issues := issue.New(pool, projects, time.Now)

	if cfg.DataDir == "" {
		return errors.New("DATA_DIR is required")
	}
	files, err := blob.NewLocalFS(cfg.DataDir)
	if err != nil {
		return err
	}
	maxUploadMB := cfg.MaxUploadMB
	if maxUploadMB == 0 {
		maxUploadMB = 25
	}
	attachments := attachment.New(pool, issues, files, &blob.Locks{}, int64(maxUploadMB)<<20, time.Now)
	issues.SetLinker(attachments)
	// At start and then hourly until shutdown, expired pending uploads,
	// unreferenced blobs and leftover files are removed.
	go attachments.RunCleanup(ctx, time.Hour, logger)

	milestones := milestone.New(pool, projects, time.Now)
	labels := label.New(pool, time.Now)
	comments := comment.New(pool, issues, attachments, time.Now)

	// Webhook deliveries: changes are queued in the transaction that makes
	// them and worked by the River client below.
	sender := delivery.NewSender(delivery.SenderOptions{AllowPrivate: cfg.WebhookAllowPrivate})
	worker := &delivery.Worker{Sender: sender}
	queue, err := delivery.NewClient(pool, worker, false)
	if err != nil {
		return err
	}
	webhooks := webhook.New(pool, webhook.Options{
		AllowPrivate: cfg.WebhookAllowPrivate, BaseURL: baseURL.String(),
		Builder: linearpayload.New(baseURL.String()), Queue: queue,
	})
	worker.Service = webhooks
	webhooks.SetSender(sender)
	// Every change also notifies the people it concerns and goes out as a
	// live event, in the same transaction.
	// One sender serves every channel of every person. Channels are set up by
	// every member, so private addresses follow their own switch, closed by
	// default, not the webhooks' one.
	// The instance's Telegram bot, when it has a token and the token works.
	// The sender gets it as a nil interface when it is off, not as a nil
	// pointer, so that a send to a Telegram channel fails with a plain reason.
	telegramBot, telegramName := startTelegramBot(ctx, cfg.TelegramBotToken, telegram.Options{}, logger)
	var telegramSender channel.Telegram
	if telegramBot != nil {
		telegramSender = telegramBot
	}
	channels := channel.NewSender(channel.Options{AllowPrivate: cfg.NotificationAllowPrivate, Telegram: telegramSender})
	notifications := notification.New(pool, notification.Options{
		Now: time.Now, EmailEnabled: cfg.SMTP.Enabled,
		Channels: channels, AllowPrivate: cfg.NotificationAllowPrivate, BaseURL: baseURL.String(),
		TelegramBot: telegramName, Logger: logger,
	})
	if telegramBot != nil {
		// Answers the people who connect their chats. It stops before the
		// pool closes, whatever path leaves Run.
		pollCtx, stopPoll := context.WithCancel(ctx)
		pollDone := make(chan struct{})
		go func() {
			defer close(pollDone)
			notifications.RunTelegram(pollCtx, telegramBot, telegramName, logger)
		}()
		defer func() {
			stopPoll()
			<-pollDone
		}()
	}
	// Notifications that go beyond the inbox are batched per person and
	// delivered by a River client with its own queue: one job per batch,
	// one per channel send.
	notifyQueue, err := notification.NewClient(pool,
		&notification.BatchWorker{Service: notifications}, &notification.ChannelWorker{Service: notifications})
	if err != nil {
		return err
	}
	notifications.SetQueue(notifyQueue)
	notifications.SetBatch(notifications)
	liveNotifier := live.NewPublisher(time.Now)
	notifications.SetLive(liveNotifier)
	// Due dates are checked, and stranded batches recovered, every hour; old
	// read notifications are removed every day.
	go notifications.RunDue(ctx, time.Hour, logger)
	go notifications.RunCleanup(ctx, 24*time.Hour, logger)
	emit := live.FanOut{webhooks, notifications, liveNotifier}
	issues.SetEmitter(emit)
	projects.SetEmitter(emit)
	comments.SetEmitter(emit)
	labels.SetEmitter(emit)
	milestones.SetEmitter(emit)
	// States, projects, members and attachments are live events only:
	// webhooks never see them.
	projects.SetLive(liveNotifier)
	attachments.SetLive(liveNotifier)
	// One connection listens for the live events and hands them to the open
	// streams; Close at shutdown ends the streams.
	hub := live.NewHub(func(ctx context.Context) (*pgx.Conn, error) {
		c, err := pgx.ParseConfig(cfg.DatabaseURL)
		if err != nil {
			return nil, err
		}
		c.RuntimeParams["application_name"] = liveListenApp
		return pgx.ConnectConfig(ctx, c)
	}, live.NewNames(q.New(pool)), logger)
	hubDone := make(chan struct{})
	go func() {
		defer close(hubDone)
		hub.Run(ctx)
	}()
	// Whatever path leaves Run, the hub stops before the pool closes.
	defer func() {
		hub.Close()
		<-hubDone
	}()
	// At start and then hourly, deliveries whose job is gone are failed, and
	// finished deliveries beyond the newest 50 per webhook are removed. Every
	// minute in between, deliveries whose job River rescued and discarded are
	// failed too.
	go webhooks.RunCleanup(ctx, time.Hour, logger)
	go webhooks.RunRecovery(ctx, time.Minute, logger)
	// Git hostings: received events are queued and applied one by one by a
	// second River client with its own queue.
	gits := gitlink.New(pool, gitlink.Options{BaseURL: baseURL.String()})
	gits.SetLive(liveNotifier)
	gitQueue, err := gitlink.NewClient(pool, &gitlink.Worker{Service: gits})
	if err != nil {
		return err
	}
	gits.SetQueue(gitQueue)
	// Every few minutes: events whose job is gone are failed (they can be
	// processed again), finished events older than seven days are removed.
	go gits.RunCleanup(ctx, 5*time.Minute, logger)
	// Email: messages are stored with their job in the transaction that causes
	// them and sent by another River client, built only when SMTP is set up.
	// The sender stays a nil interface when it is not, so the service sees
	// email as off.
	var smtpSender mail.Sender
	var mailQueue *river.Client[pgx.Tx]
	if cfg.SMTP.Enabled() {
		smtpSender = mail.NewSMTPSender(cfg.SMTP, baseURL.Hostname())
	}
	mailer := email.New(pool, email.Options{
		Sender: smtpSender, SMTP: cfg.SMTP, BaseURL: baseURL.String(), Now: time.Now, Logger: logger,
	})
	if mailer.Enabled() {
		mailQueue, err = email.NewClient(pool, &email.Worker{Service: mailer})
		if err != nil {
			return err
		}
		mailer.SetQueue(mailQueue)
		if mailer.Settings().BaseURLLocal {
			logger.Warn("links in emails point to a local address; set BASE_URL", slog.String("base_url", baseURL.String()))
		}
		// Hourly: waiting messages whose job is gone are failed, finished
		// messages older than 30 days are removed.
		go mailer.RunCleanup(ctx, time.Hour, logger)
		// Batches send email only when email can be sent.
		notifications.SetEmail(mailer)
	} else {
		// Nothing sends messages left waiting from a run with email on:
		// they are failed, so invites do not show them as sending forever.
		// Their jobs end without sending if email is turned on again.
		if n, err := mailer.FailUnsendable(ctx, email.ReasonNotConfigured); err != nil {
			logger.Error("could not fail waiting email messages", slog.String("error", err.Error()))
		} else if n > 0 {
			logger.Info("waiting email messages failed: email is not configured", slog.Int64("count", n))
		}
	}
	accounts.SetMailer(mailer)
	var limiter *ratelimit.Limiter
	if cfg.APIRateLimit > 0 {
		limiter = ratelimit.New(cfg.APIRateLimit, time.Now)
	}
	authenticate := authn.Middleware(accounts, baseURL, logger, cfg.TrustedProxies...)
	limit := ratelimit.Middleware(limiter, apiKeyUser)
	router := httpapi.NewRouter(httpapi.Deps{
		Ready: func(c context.Context) error { return store.Ready(c, pool, migrations) },
		UI:    ui,
		NativeGraphQL: native.NewHandler(native.Deps{
			Accounts: accounts, Projects: projects, Issues: issues, Audit: audit.New(pool),
			Milestones: milestones, Labels: labels, Comments: comments, Attachments: attachments,
			Timeline: timeline.New(pool), Webhooks: webhooks, Git: gits, Notifications: notifications, Email: mailer, BaseURL: baseURL, Logger: logger,
		}),
		LinearGraphQL: linear.NewHandler(linear.Deps{
			Accounts: accounts, Projects: projects, Issues: issues, Milestones: milestones,
			Labels: labels, Comments: comments, Attachments: attachments,
			Webhooks: webhooks, Git: gits, BaseURL: baseURL, Logger: logger,
		}),
		MCP: mcpserver.NewHandler(mcpserver.Deps{
			Accounts: accounts, Projects: projects, Issues: issues, Milestones: milestones,
			Labels: labels, Comments: comments, Attachments: attachments, Git: gits,
			BaseURL: baseURL, Logger: logger,
		}),
		BaseURL:     baseURL,
		Logger:      logger,
		Auth:        func(h http.Handler) http.Handler { return authenticate(limit(h)) },
		Attachments: attachments,
		Git:         gits,
		Events:      live.Handler(hub, accounts, live.Heartbeat, logger),
	})

	// The queue runs on a context that a shutdown signal does not cancel:
	// running deliveries get their time to finish (see stopQueue). Whatever
	// path leaves Run, the queue is stopped before the pool closes.
	stopDeliveries := sync.OnceFunc(func() { stopQueue(queue, "delivery", queueSoftStop, queueHardStop, logger) })
	if err := queue.Start(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("start delivery queue: %w", err)
	}
	defer stopDeliveries()
	stopGit := sync.OnceFunc(func() { stopQueue(gitQueue, "git", queueSoftStop, queueHardStop, logger) })
	if err := gitQueue.Start(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("start git queue: %w", err)
	}
	defer stopGit()
	stopNotify := sync.OnceFunc(func() { stopQueue(notifyQueue, "notifications", queueSoftStop, queueHardStop, logger) })
	if err := notifyQueue.Start(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("start notifications queue: %w", err)
	}
	defer stopNotify()
	stopMail := func() {}
	if mailQueue != nil {
		stopMail = sync.OnceFunc(func() { stopQueue(mailQueue, "email", queueSoftStop, queueHardStop, logger) })
		if err := mailQueue.Start(context.WithoutCancel(ctx)); err != nil {
			return fmt.Errorf("start email queue: %w", err)
		}
		defer stopMail()
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
	}
	srv := newServer(router)
	// Event streams never go idle: they end when the hub closes.
	srv.RegisterOnShutdown(hub.Close)
	addr := ln.Addr().String()
	logger.Info("listening", slog.String("addr", addr))
	if onListen != nil {
		onListen(addr)
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		// The queue stops in parallel with the server; the pool closes after both.
		queueDone := make(chan struct{})
		go func() {
			defer close(queueDone)
			var wg sync.WaitGroup
			wg.Go(stopDeliveries)
			wg.Go(stopGit)
			wg.Go(stopNotify)
			wg.Go(stopMail)
			wg.Wait()
		}()
		err := srv.Shutdown(shutdownCtx)
		<-queueDone
		if err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}

// startTelegramBot builds the bot's client and asks Telegram who it is. With
// no token, or when the question fails, the bot stays off: a warning is logged
// (it never holds the token) and the instance runs without Telegram.
func startTelegramBot(ctx context.Context, token string, o telegram.Options, logger *slog.Logger) (*telegram.Client, string) {
	if token == "" {
		return nil, ""
	}
	bot := telegram.New(token, o)
	name, err := bot.GetMe(ctx)
	if err != nil {
		logger.Warn("telegram bot is off: getMe failed", slog.String("error", err.Error()))
		return nil, ""
	}
	logger.Info("telegram bot ready", slog.String("bot", name))
	return bot, name
}

// queueStopper is the part of the River client that stopQueue uses.
type queueStopper interface {
	Stop(ctx context.Context) error
	StopAndCancel(ctx context.Context) error
}

// stopQueue stops taking new jobs and gives running ones soft to finish. If
// they do not, they are canceled (a canceled attempt is put back and retried
// later) and waited for up to hard. name tells the queue apart in the logs.
func stopQueue(q queueStopper, name string, soft, hard time.Duration, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), soft)
	defer cancel()
	err := q.Stop(ctx)
	if err == nil {
		return
	}
	logger.Warn("queue did not stop in time, canceling running attempts",
		slog.String("queue", name), slog.String("error", err.Error()))
	ctx, cancelHard := context.WithTimeout(context.Background(), hard)
	defer cancelHard()
	if err := q.StopAndCancel(ctx); err != nil {
		logger.Error("queue hard stop failed", slog.String("queue", name), slog.String("error", err.Error()))
	}
}

// newServer builds the HTTP server with connection timeouts, so slow or idle
// clients cannot pile up connections.
func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// apiKeyUser returns the user of a request authenticated by an API key.
func apiKeyUser(r *http.Request) (uuid.UUID, bool) {
	a, ok := authn.ActorFrom(r.Context())
	if !ok || a.Via != "api_key" {
		return uuid.Nil, false
	}
	return a.User.ID, true
}
