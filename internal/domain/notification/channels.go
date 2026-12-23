package notification

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/notify"
	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	// MaxChannels is how many channels one person may have.
	MaxChannels    = 10
	maxChannelName = 100
	// maxChannelError is the longest last_error of a channel.
	maxChannelError = 300
	// secretBytes is the length of a generated signing secret.
	secretBytes = 32
)

// ChannelSender sends a digest to a channel. channel.Sender is one.
type ChannelSender interface {
	Send(ctx context.Context, k channel.Kind, c channel.Config, d notify.Digest) error
}

// Channel is one of a person's own places to receive notifications. Target
// is what may be shown of where it points; the settings behind it (webhook
// addresses with tokens, access tokens, signing secrets) never leave the
// service.
type Channel struct {
	ID            uuid.UUID
	Kind          channel.Kind
	Name          string
	Target        string
	LastSuccessAt *time.Time
	LastErrorAt   *time.Time
	LastError     *string
	CreatedAt     time.Time
}

// ChannelInput is what a person gives to add a channel; which fields count
// depends on the kind.
type ChannelInput struct {
	Kind                      channel.Kind
	Name                      string
	URL, Server, Topic, Token string
}

// TestResult is the outcome of a test send.
type TestResult struct {
	OK    bool
	Error string
}

var errChannelNotFound = kit.NotFoundError{Entity: "Channel"}

// defaultNames are given to channels added without a name.
var defaultNames = map[channel.Kind]string{
	channel.KindTelegram: "Telegram", channel.KindDiscord: "Discord", channel.KindNtfy: "ntfy",
	channel.KindSlack: "Slack", channel.KindWebhook: "Webhook",
}

type channelRow struct {
	ID            uuid.UUID
	Kind          string
	Name          string
	Config        []byte
	LastSuccessAt *time.Time
	LastErrorAt   *time.Time
	LastError     *string
	CreatedAt     time.Time
}

func toChannel(r channelRow) (Channel, channel.Config, error) {
	var cfg channel.Config
	if err := json.Unmarshal(r.Config, &cfg); err != nil {
		return Channel{}, cfg, fmt.Errorf("channel config: %w", err)
	}
	k := channel.Kind(r.Kind)
	return Channel{
		ID: r.ID, Kind: k, Name: r.Name, Target: channel.Mask(k, cfg),
		LastSuccessAt: r.LastSuccessAt, LastErrorAt: r.LastErrorAt, LastError: r.LastError, CreatedAt: r.CreatedAt,
	}, cfg, nil
}

// validChannelName trims a channel name and checks it.
func validChannelName(v string) (string, error) {
	v = strings.TrimSpace(v)
	if strings.ContainsRune(v, 0) {
		return "", kit.Input("name", kit.ReasonInvalidFormat, "contains an invalid character")
	}
	if utf8.RuneCountInString(v) > maxChannelName {
		return "", kit.Input("name", kit.ReasonTooLong, "is too long").With("max", maxChannelName)
	}
	return v, nil
}

// Channels lists the person's channels, the oldest first.
func (s *Service) Channels(ctx context.Context, user uuid.UUID) ([]Channel, error) {
	rows, err := s.q.ListChannels(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	out := make([]Channel, len(rows))
	for i, r := range rows {
		out[i], _, err = toChannel(channelRow(r))
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CreateChannel adds a channel. For a generic webhook it also returns the
// signing secret, which is shown once and never read again. A new channel
// takes the default choices: nothing is stored for it.
func (s *Service) CreateChannel(ctx context.Context, user uuid.UUID, in ChannelInput) (Channel, string, error) {
	cfg := channel.Config{URL: strings.TrimSpace(in.URL), Server: strings.TrimSpace(in.Server), Topic: strings.TrimSpace(in.Topic), Token: strings.TrimSpace(in.Token)}
	// Only what the kind uses is kept.
	switch in.Kind {
	case channel.KindDiscord, channel.KindSlack:
		cfg = channel.Config{URL: cfg.URL}
	case channel.KindWebhook:
		cfg = channel.Config{URL: cfg.URL}
	case channel.KindNtfy:
		cfg = channel.Config{Server: cfg.Server, Topic: cfg.Topic, Token: cfg.Token}
	}
	if err := channel.Validate(in.Kind, cfg, s.opts.AllowPrivate); err != nil {
		return Channel{}, "", err
	}
	if in.Kind == channel.KindNtfy && cfg.Server == "" {
		cfg.Server = channel.DefaultNtfyServer
	}
	name, err := validChannelName(in.Name)
	if err != nil {
		return Channel{}, "", err
	}
	if name == "" {
		name = defaultNames[in.Kind]
	}
	var secret string
	if in.Kind == channel.KindWebhook {
		if secret, err = newSecret(); err != nil {
			return Channel{}, "", err
		}
		cfg.Secret = secret
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return Channel{}, "", fmt.Errorf("channel config: %w", err)
	}

	var out Channel
	err = kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		if err := db.LockUserChannels(ctx, user.String()); err != nil {
			return fmt.Errorf("lock channels: %w", err)
		}
		n, err := db.CountChannels(ctx, user)
		if err != nil {
			return fmt.Errorf("count channels: %w", err)
		}
		if n >= MaxChannels {
			return kit.Input("kind", kit.ReasonTooMany, "too many channels").With("max", MaxChannels)
		}
		row, err := db.InsertChannel(ctx, q.InsertChannelParams{UserID: user, Kind: string(in.Kind), Name: name, Config: raw, Now: s.opts.Now()})
		if err != nil {
			return fmt.Errorf("insert channel: %w", err)
		}
		out, _, err = toChannel(channelRow(row))
		return err
	})
	if err != nil {
		return Channel{}, "", err
	}
	return out, secret, nil
}

func newSecret() (string, error) {
	b := make([]byte, secretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// RenameChannel renames one of the person's channels.
func (s *Service) RenameChannel(ctx context.Context, user, id uuid.UUID, name string) (Channel, error) {
	name, err := validChannelName(name)
	if err != nil {
		return Channel{}, err
	}
	if name == "" {
		return Channel{}, kit.Input("name", kit.ReasonRequired, "is required")
	}
	row, err := s.q.RenameChannel(ctx, q.RenameChannelParams{ID: id, UserID: user, Name: name, Now: s.opts.Now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return Channel{}, errChannelNotFound
	}
	if err != nil {
		return Channel{}, fmt.Errorf("rename channel: %w", err)
	}
	c, _, err := toChannel(channelRow(row))
	return c, err
}

// DeleteChannel removes one of the person's channels and their choices for it.
func (s *Service) DeleteChannel(ctx context.Context, user, id uuid.UUID) error {
	return kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		n, err := db.DeleteChannel(ctx, q.DeleteChannelParams{ID: id, UserID: user})
		if err != nil {
			return fmt.Errorf("delete channel: %w", err)
		}
		if n == 0 {
			return errChannelNotFound
		}
		if err := db.DeleteChannelPrefs(ctx, q.DeleteChannelPrefsParams{UserID: user, Target: id.String()}); err != nil {
			return fmt.Errorf("delete channel prefs: %w", err)
		}
		return nil
	})
}

// TestChannel sends a test message to one of the person's channels and
// waits for the answer. The outcome is also kept on the channel.
func (s *Service) TestChannel(ctx context.Context, user, id uuid.UUID) (TestResult, error) {
	row, err := s.q.GetChannel(ctx, q.GetChannelParams{ID: id, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		return TestResult{}, errChannelNotFound
	}
	if err != nil {
		return TestResult{}, fmt.Errorf("get channel: %w", err)
	}
	c, cfg, err := toChannel(channelRow(row))
	if err != nil {
		return TestResult{}, err
	}
	if s.opts.Channels == nil {
		return TestResult{Error: "sending is not set up"}, nil
	}
	sendCtx, cancel := context.WithTimeout(ctx, channel.Timeout)
	defer cancel()
	sendErr := s.opts.Channels.Send(sendCtx, c.Kind, cfg, s.testDigest())
	now := s.opts.Now()
	if sendErr == nil {
		if err := s.q.ChannelSucceeded(ctx, q.ChannelSucceededParams{ID: id, Now: &now}); err != nil {
			return TestResult{}, fmt.Errorf("channel succeeded: %w", err)
		}
		return TestResult{OK: true}, nil
	}
	text := ChannelErrorText(sendErr)
	if err := s.q.ChannelFailed(ctx, q.ChannelFailedParams{ID: id, Now: &now, Error: &text}); err != nil {
		return TestResult{}, fmt.Errorf("channel failed: %w", err)
	}
	return TestResult{Error: text}, nil
}

// ChannelErrorText is the error of a send as it is shown and kept on the
// channel. It is the text of a *channel.Error, which holds no address or
// secret; any other error is not shown.
func ChannelErrorText(err error) string {
	var e *channel.Error
	if errors.As(err, &e) && e.Text != "" {
		return webhook.CleanText(e.Text, maxChannelError)
	}
	return "sending failed"
}

// testDigest is the message of a test send: one event for no issue.
func (s *Service) testDigest() notify.Digest {
	d := notify.Digest{Issues: []notify.IssueDigest{{Events: []notify.Event{{Kind: "test", At: s.opts.Now()}}}}}
	if s.opts.BaseURL != "" {
		d.InboxURL = s.opts.BaseURL + "/inbox"
	}
	return d
}
