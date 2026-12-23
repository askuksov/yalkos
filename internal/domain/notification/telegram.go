package notification

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/notify/telegram"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	// telegramLinkTTL is how long a link code works.
	telegramLinkTTL = 15 * time.Minute
	// linkCodeBytes is the length of a link code before it is written out.
	linkCodeBytes = 16
	// maxLinkCode is the longest text taken for a code; Telegram allows 64.
	maxLinkCode = 64
	// maxTelegramUsername is the longest username kept on a channel.
	maxTelegramUsername = 64

	// telegramLockSQL takes the lock that lets one process poll the bot. The
	// lock belongs to the connection that took it.
	telegramLockSQL = "SELECT pg_try_advisory_lock(hashtext('yalkos:telegram'))"

	defaultPollTimeout = 50 * time.Second
	defaultLockRetry   = time.Minute
	defaultBackoff     = 30 * time.Second
)

// Replies of the bot.
const (
	replyExpired      = "This link has expired. Open Yalkos to get a new one."
	replyHelp         = "Use the link from Yalkos settings to connect."
	replyDisconnected = "Disconnected."
	replyTooMany      = "You have too many channels. Remove one in Yalkos settings and try again."
)

// ErrTelegramOff means that the instance has no Telegram bot.
var ErrTelegramOff = errors.New("telegram is not configured")

// TelegramTiming holds the waits of the bot's poller; a zero value is the
// default. Tests shorten them.
type TelegramTiming struct {
	// PollTimeout is how long one getUpdates call waits for news (50 s).
	PollTimeout time.Duration
	// LockRetry is the wait between tries to take the lock that lets one
	// process poll (1 minute).
	LockRetry time.Duration
	// Backoff is the wait after a failed call (30 s).
	Backoff time.Duration
}

func (t TelegramTiming) withDefaults() TelegramTiming {
	if t.PollTimeout <= 0 {
		t.PollTimeout = defaultPollTimeout
	}
	if t.LockRetry <= 0 {
		t.LockRetry = defaultLockRetry
	}
	if t.Backoff <= 0 {
		t.Backoff = defaultBackoff
	}
	return t
}

// TelegramBot is the username of the instance's bot; empty when it is off.
func (s *Service) TelegramBot() string { return s.opts.TelegramBot }

// CreateTelegramLink makes a code that connects a Telegram chat to the person
// and returns the address that opens the bot with it. The code works once, for
// fifteen minutes, and replaces the person's earlier ones. Only its hash is
// stored.
func (s *Service) CreateTelegramLink(ctx context.Context, viewer uuid.UUID) (string, error) {
	if s.opts.TelegramBot == "" {
		return "", ErrTelegramOff
	}
	b := make([]byte, linkCodeBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate link code: %w", err)
	}
	// URL-safe, and what Telegram allows in a start parameter.
	code := base64.RawURLEncoding.EncodeToString(b)
	now := s.opts.Now()
	hash := hashLinkCode(code)
	err := kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		if err := db.DeleteTelegramLinkCodes(ctx, q.DeleteTelegramLinkCodesParams{UserID: viewer, Now: now}); err != nil {
			return fmt.Errorf("delete link codes: %w", err)
		}
		if err := db.InsertTelegramLinkCode(ctx, q.InsertTelegramLinkCodeParams{CodeHash: hash, UserID: viewer, ExpiresAt: now.Add(telegramLinkTTL)}); err != nil {
			return fmt.Errorf("insert link code: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return "https://t.me/" + s.opts.TelegramBot + "?start=" + code, nil
}

func hashLinkCode(code string) []byte {
	h := sha256.Sum256([]byte(code))
	return h[:]
}

// RunTelegram answers the bot's messages until ctx ends: it connects chats
// that bring a valid link code and disconnects those that send /stop. Only one
// process polls a bot at a time, so the poller first takes a lock in the
// database and, without it, tries again every minute. Nothing it logs holds
// the bot token or a link code.
func (s *Service) RunTelegram(ctx context.Context, bot *telegram.Client, botName string, logger *slog.Logger) {
	t := s.opts.Telegram.withDefaults()
	waiting := false
	for ctx.Err() == nil {
		conn, err := s.lockTelegram(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("telegram bot: could not take the polling lock", slog.String("error", err.Error()))
			}
			sleep(ctx, t.LockRetry)
			continue
		}
		if conn == nil {
			if !waiting {
				logger.Info("telegram bot: another process polls, waiting")
				waiting = true
			}
			sleep(ctx, t.LockRetry)
			continue
		}
		waiting = false
		logger.Info("telegram bot: polling", slog.String("bot", botName))
		s.pollTelegram(ctx, conn, bot, botName, t, logger)
		// Closing the connection ends its session, and with it the lock.
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = conn.Close(closeCtx)
		cancel()
	}
}

// lockTelegram takes the polling lock on a connection of its own. It returns
// nil when another process holds the lock.
func (s *Service) lockTelegram(ctx context.Context) (*pgx.Conn, error) {
	c, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var got bool
	if err := c.QueryRow(ctx, telegramLockSQL).Scan(&got); err != nil {
		c.Release()
		return nil, err
	}
	if !got {
		c.Release()
		return nil, nil
	}
	// Leaves the pool, so that the lock is not handed to other work.
	return c.Hijack(), nil
}

// pollTelegram polls while ctx lives and conn, which holds the lock, is alive.
func (s *Service) pollTelegram(ctx context.Context, conn *pgx.Conn, bot *telegram.Client, botName string, t TelegramTiming, logger *slog.Logger) {
	conflict := false
	for ctx.Err() == nil {
		if err := conn.Ping(ctx); err != nil {
			if ctx.Err() == nil {
				logger.Warn("telegram bot: lost the polling lock", slog.String("error", err.Error()))
			}
			return
		}
		offset, err := s.telegramOffset(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("telegram bot: could not read the offset", slog.String("error", err.Error()))
			}
			sleep(ctx, t.Backoff)
			continue
		}
		updates, err := bot.GetUpdates(ctx, offset, t.PollTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var te *telegram.Error
			switch {
			case errors.As(err, &te) && te.Code == 409:
				// Another process polls this bot, or a webhook is set for it.
				if !conflict {
					logger.Warn("telegram bot: another process is polling this bot, waiting")
					conflict = true
				}
			default:
				logger.Warn("telegram bot: getUpdates failed", slog.String("error", err.Error()))
			}
			sleep(ctx, t.Backoff)
			continue
		}
		conflict = false
		next := int64(0)
		for _, u := range updates {
			if ctx.Err() != nil {
				break
			}
			done := s.handleTelegram(ctx, bot, botName, u, logger)
			if ctx.Err() != nil && !done {
				// Stopped before its work was stored: the update may have
				// got no reply, so it is asked for again after the restart.
				break
			}
			// A link or unlink that was stored is not handled again: its
			// reply may be lost, but a replay would find the code spent.
			next = max(next, u.ID+1)
			if ctx.Err() != nil {
				break
			}
		}
		if next > 0 {
			// Saved even when the poller is being stopped: what was handled is not handled again.
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if err := s.q.SetTelegramOffset(saveCtx, next); err != nil {
				logger.Warn("telegram bot: could not save the offset", slog.String("error", err.Error()))
			}
			cancel()
		}
	}
}

// telegramOffset is the offset to ask updates from: after the last one handled.
func (s *Service) telegramOffset(ctx context.Context) (int64, error) {
	off, err := s.q.TelegramOffset(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return off, err
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// handleTelegram acts on one message to the bot. Only private chats count:
// the bot ignores groups. The text of a message may be a link code, so it is
// never logged. done tells that a /start or /stop finished its transaction,
// whether or not the reply went out; other messages change nothing, and
// answering them twice does no harm.
func (s *Service) handleTelegram(ctx context.Context, bot *telegram.Client, botName string, u telegram.Update, logger *slog.Logger) (done bool) {
	if u.ChatType != "private" || u.ChatID == 0 {
		return false
	}
	cmd, arg := parseCommand(u.Text, botName)
	var reply string
	var err error
	switch {
	case cmd == "/start" && arg != "":
		reply, err = s.connectTelegram(ctx, u.ChatID, u.Username, arg)
		done = err == nil
	case cmd == "/stop":
		reply, err = s.disconnectTelegram(ctx, u.ChatID)
		done = err == nil
	default:
		reply = replyHelp
	}
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("telegram bot: could not handle a message", slog.String("error", err.Error()))
		}
		return done
	}
	if err := bot.SendMessage(ctx, u.ChatID, reply); err != nil && ctx.Err() == nil {
		logger.Warn("telegram bot: could not reply", slog.String("error", ChannelErrorText(err)))
	}
	return done
}

// parseCommand splits "/start@bot code" into the command and its first
// argument. Text that is not a command, or is meant for another bot, has none.
func parseCommand(text, botName string) (cmd, arg string) {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return "", ""
	}
	name, to, _ := strings.Cut(fields[0], "@")
	if to != "" && !strings.EqualFold(to, botName) {
		return "", ""
	}
	if len(fields) > 1 {
		arg = fields[1]
	}
	return strings.ToLower(name), arg
}

// connectTelegram spends a link code to give the person's account a channel
// for the chat, and words the reply. A failure to store is an error; a code
// that does not work is a reply.
func (s *Service) connectTelegram(ctx context.Context, chatID int64, username, code string) (string, error) {
	if len(code) > maxLinkCode {
		return replyExpired, nil
	}
	username = strings.TrimSpace(webhook.CleanText(strings.TrimPrefix(username, "@"), maxTelegramUsername))
	cfg, err := json.Marshal(channel.Config{ChatID: chatID, Username: username})
	if err != nil {
		return "", fmt.Errorf("channel config: %w", err)
	}
	name := "Telegram"
	if username != "" {
		name += " @" + username
	}
	reply := replyExpired
	err = kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		reply = replyExpired
		user, err := db.ConsumeTelegramLinkCode(ctx, q.ConsumeTelegramLinkCodeParams{CodeHash: hashLinkCode(code), Now: s.opts.Now()})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("consume link code: %w", err)
		}
		who, err := db.GetUserByID(ctx, user)
		if err != nil {
			return fmt.Errorf("get user: %w", err)
		}
		if who.Disabled {
			return nil
		}
		if err := db.LockUserChannels(ctx, user.String()); err != nil {
			return fmt.Errorf("lock channels: %w", err)
		}
		reply = "Connected to Yalkos as " + html.EscapeString(who.Name) + "."
		// A chat linked again is not given a second channel.
		if _, err := db.TelegramChannelOfChat(ctx, q.TelegramChannelOfChatParams{UserID: user, ChatID: strconv.FormatInt(chatID, 10)}); err == nil {
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("find channel: %w", err)
		}
		n, err := db.CountChannels(ctx, user)
		if err != nil {
			return fmt.Errorf("count channels: %w", err)
		}
		if n >= MaxChannels {
			// Rolled back: the code stays good once there is room.
			return errTelegramFull
		}
		if _, err := db.InsertChannel(ctx, q.InsertChannelParams{UserID: user, Kind: string(channel.KindTelegram), Name: name, Config: cfg, Now: s.opts.Now()}); err != nil {
			return fmt.Errorf("insert channel: %w", err)
		}
		return nil
	})
	if errors.Is(err, errTelegramFull) {
		return replyTooMany, nil
	}
	if err != nil {
		return "", err
	}
	return reply, nil
}

var errTelegramFull = errors.New("too many channels")

// disconnectTelegram removes every channel that points at the chat, with the
// choices made for it, whoever's it is.
func (s *Service) disconnectTelegram(ctx context.Context, chatID int64) (string, error) {
	err := kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		gone, err := db.DeleteTelegramChannelsOfChat(ctx, strconv.FormatInt(chatID, 10))
		if err != nil {
			return fmt.Errorf("delete channels: %w", err)
		}
		for _, c := range gone {
			if err := db.DeleteChannelPrefs(ctx, q.DeleteChannelPrefsParams{UserID: c.UserID, Target: c.ID.String()}); err != nil {
				return fmt.Errorf("delete channel prefs: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return replyDisconnected, nil
}
