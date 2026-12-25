package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/notify"
	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Mailer queues outgoing email in a caller's transaction; *email.Service is
// one.
type Mailer interface {
	Enabled() bool
	Queue(ctx context.Context, tx pgx.Tx, db *q.Queries, o email.Outgoing) (bool, error)
}

const (
	// mailLang is the language of notification emails: English only for now.
	mailLang = "en"
	// recordTimeout bounds recording the outcome of a send; it runs
	// detached from the attempt's deadline.
	recordTimeout = 3 * time.Second
)

// emailOn tells whether batches send an email.
func (s *Service) emailOn() bool { return s.mailer != nil && s.mailer.Enabled() }

// item is a notification to tell, with its event worded.
type item struct {
	row   q.UndispatchedNotificationsRow
	event notify.Event
}

// dispatch builds the person's messages from the loaded notifications and
// queues them in tx: one email and one send per channel, each with the
// categories enabled for it. Notifications already read, those of deleted
// issues, those of issues the person can no longer see and everything of a
// disabled person go nowhere: they count as handed over. A notification whose
// details cannot be read, and an email that cannot be written, are skipped
// with a log line instead of failing the batch again and again: the rest
// still goes out. Database errors fail the batch, which River retries.
func (s *Service) dispatch(ctx context.Context, tx pgx.Tx, db *q.Queries, user uuid.UUID, rows []q.UndispatchedNotificationsRow) error {
	who, err := db.NotificationRecipient(ctx, user)
	if err != nil {
		return fmt.Errorf("notification recipient: %w", err)
	}
	if who.Disabled {
		return nil
	}
	var keep []item
	for _, r := range rows {
		if r.ReadAt != nil || r.IssueDeleted || !r.Visible {
			continue
		}
		e, err := toEvent(r)
		if err != nil {
			// The details are the person's content: only the row is named.
			s.opts.Logger.Warn("notification skipped: its details cannot be read",
				slog.String("notification", r.ID.String()), slog.String("kind", r.Kind))
			continue
		}
		keep = append(keep, item{row: r, event: e})
	}
	if len(keep) == 0 {
		return nil
	}
	prefRows, err := db.NotificationPrefsOf(ctx, []uuid.UUID{user})
	if err != nil {
		return fmt.Errorf("notification prefs: %w", err)
	}
	stored := make([]Pref, len(prefRows))
	for i, p := range prefRows {
		stored[i] = Pref{Category: Category(p.Category), Target: Target(p.Target), Enabled: p.Enabled}
	}
	prefs := NewPrefs(stored)
	channels, err := db.NotificationChannelsOf(ctx, []uuid.UUID{user})
	if err != nil {
		return fmt.Errorf("notification channels: %w", err)
	}
	recipient := notify.Recipient{ID: user.String(), Email: who.Email, Name: who.Name}
	// for selects the notifications of the categories a target takes.
	forTarget := func(t Target) []item {
		return slices.DeleteFunc(slices.Clone(keep), func(it item) bool {
			return !prefs.Enabled(CategoryOf(Kind(it.row.Kind)), t)
		})
	}
	if s.emailOn() {
		if sel := forTarget(TargetEmail); len(sel) > 0 {
			if err := s.queueEmail(ctx, tx, db, user, s.digest(recipient, sel)); err != nil {
				return err
			}
		}
	}
	for _, ch := range channels {
		sel := forTarget(Target(ch.ID.String()))
		if len(sel) == 0 {
			continue
		}
		if s.queue == nil {
			return errNoQueue
		}
		d := capped(s.digest(recipient, sel))
		if _, err := s.queue.InsertTx(ctx, tx, ChannelArgs{ChannelID: ch.ID, Digest: d}, nil); err != nil {
			return fmt.Errorf("queue channel send: %w", err)
		}
	}
	return nil
}

// digest groups notifications, oldest first, by issue: the issue with the
// newest notification first, the events of each in order. It lists every
// issue and counts them all; capped cuts it for a message.
func (s *Service) digest(to notify.Recipient, items []item) notify.Digest {
	type group struct {
		issue  notify.IssueDigest
		newest time.Time
	}
	var groups []*group
	byIssue := map[uuid.UUID]*group{}
	for _, it := range items {
		r := it.row
		g := byIssue[r.IssueID]
		if g == nil {
			identifier := fmt.Sprintf("%s-%d", r.ProjectKey, r.Number)
			g = &group{issue: notify.IssueDigest{Identifier: identifier, Title: r.Title, URL: s.opts.BaseURL + "/issue/" + identifier}}
			byIssue[r.IssueID] = g
			groups = append(groups, g)
		}
		g.issue.Events = append(g.issue.Events, it.event)
		g.newest = r.CreatedAt
	}
	slices.SortStableFunc(groups, func(a, b *group) int { return b.newest.Compare(a.newest) })
	d := notify.Digest{
		Recipient: to, InboxURL: s.opts.BaseURL + "/inbox", SettingsURL: s.opts.BaseURL + "/settings/notifications",
		TotalEvents: len(items), TotalIssues: len(groups),
	}
	for _, g := range groups {
		d.Issues = append(d.Issues, g.issue)
	}
	return d
}

// capped is the digest as a message lists it: at most notify.MaxIssues
// issues, the others counted in More; the totals still count everything.
func capped(d notify.Digest) notify.Digest {
	if len(d.Issues) > notify.MaxIssues {
		d.More += len(d.Issues) - notify.MaxIssues
		d.Issues = d.Issues[:notify.MaxIssues:notify.MaxIssues]
	}
	return d
}

// toEvent words the details of a stored notification for a message.
func toEvent(r q.UndispatchedNotificationsRow) (notify.Event, error) {
	n, err := toNotification(r.ID, r.Kind, nil, r.Via, r.Data, r.CreatedAt, r.ReadAt)
	if err != nil {
		return notify.Event{}, err
	}
	e := notify.Event{Kind: r.Kind, Actor: deref(r.ActorName), Via: deref(r.Via), At: r.CreatedAt,
		From: deref(n.FromState), To: deref(n.ToState), Excerpt: deref(n.Excerpt)}
	if n.DueDate != nil {
		e.DueDate = n.DueDate.Format(time.DateOnly)
	}
	return e, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// queueEmail renders the digest, capped, as an email to the recipient and
// queues it. An email that cannot be written is skipped with a log line.
func (s *Service) queueEmail(ctx context.Context, tx pgx.Tx, db *q.Queries, user uuid.UUID, full notify.Digest) error {
	d := capped(full)
	data := mail.NotificationData{
		Subject: notify.Subject(d), More: d.More,
		InboxURL: d.InboxURL, SettingsURL: d.SettingsURL, BaseURL: s.opts.BaseURL,
	}
	for _, is := range d.Issues {
		lines := make([]string, len(is.Events))
		for i, e := range is.Events {
			lines[i] = notify.Line(e)
		}
		data.Issues = append(data.Issues, mail.NotificationIssue{
			Identifier: is.Identifier, Title: strings.Join(strings.Fields(is.Title), " "), URL: is.URL, Lines: lines,
		})
	}
	m, err := mail.Render(mail.KindNotification, mailLang, d.Recipient.Email, data)
	if err != nil {
		// Render errors name the missing setting or template, never content.
		s.opts.Logger.Warn("notification email skipped: it cannot be written",
			slog.String("user", user.String()), slog.String("error", err.Error()))
		return nil
	}
	if _, err := s.mailer.Queue(ctx, tx, db, email.Outgoing{Kind: mail.KindNotification, Message: m}); err != nil {
		return fmt.Errorf("queue notification email: %w", err)
	}
	return nil
}

// errNoChannels reports a channel send with no sender set up.
var errNoChannels = errors.New("sending to channels is not set up")

// sendToChannel makes one attempt to send a message to a channel and keeps
// the outcome on it. A channel deleted meanwhile ends the job; a refusal that
// sending again would not change cancels it; any other failure returns an
// error, so that River tries again. Errors carry only the channel's safe
// error text.
func (s *Service) sendToChannel(ctx context.Context, id uuid.UUID, d notify.Digest) error {
	row, err := s.q.ChannelForSend(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get channel: %w", err)
	}
	var cfg channel.Config
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return river.JobCancel(errors.New("channel settings are not readable"))
	}
	if s.opts.Channels == nil {
		return errNoChannels
	}
	sendErr := s.opts.Channels.Send(ctx, channel.Kind(row.Kind), cfg, d)
	// A stopped client cancels the context: the attempt is not recorded,
	// River puts the job back.
	if cerr := ctx.Err(); sendErr != nil && cerr != nil && !errors.Is(cerr, context.DeadlineExceeded) {
		return cerr
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	now := s.opts.Now()
	if sendErr == nil {
		// The message went out: failing the job now would send it again.
		if err := s.q.ChannelSucceeded(rctx, q.ChannelSucceededParams{ID: id, Now: &now}); err != nil {
			s.opts.Logger.Warn("channel status not recorded",
				slog.String("channel", id.String()), slog.String("error", err.Error()))
		}
		return nil
	}
	text := ChannelErrorText(sendErr)
	if err := s.q.ChannelFailed(rctx, q.ChannelFailedParams{ID: id, Now: &now, Error: &text}); err != nil {
		return fmt.Errorf("channel failed: %w", err)
	}
	var ce *channel.Error
	if errors.As(sendErr, &ce) && ce.Permanent {
		return river.JobCancel(errors.New(text))
	}
	return errors.New(text)
}
