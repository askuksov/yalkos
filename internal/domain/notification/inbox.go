package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
)

var errIssueNotFound = kit.NotFoundError{Entity: "Issue"}

// allKinds lists every kind, to find those of a category.
var allKinds = []Kind{KindAssigned, KindUnassigned, KindMentioned, KindComment, KindState, KindDueSoon, KindOverdue}

// allCategories lists the categories in the order settings show them.
var allCategories = []Category{CategoryAssignments, CategoryMentions, CategoryComments, CategoryStates, CategoryDueDates}

// Notification is one event told to a person.
type Notification struct {
	ID    uuid.UUID
	Kind  Kind
	Actor *uuid.UUID
	// Via is where the change came from: web, mcp, api or cli.
	Via *string
	// FromState and ToState are the state names of a state change.
	FromState, ToState *string
	// Excerpt is the start of the comment, for the kinds that concern one.
	Excerpt *string
	// DueDate is the due date of a due-date notice.
	DueDate   *time.Time
	CreatedAt time.Time
	ReadAt    *time.Time
}

// InboxItem is one issue in a person's inbox: its newest notification and
// how many the inbox holds for it.
type InboxItem struct {
	IssueID uuid.UUID
	Latest  Notification
	// Count is all notifications for the issue, Unread those not read yet.
	Count, Unread int
}

const inboxCursorField = "latest"

// hiddenKinds lists the kinds the person does not want in the inbox. A
// notification exists for a category whose inbox is off when email or a
// channel is on, and must stay out of the inbox. The slice is never nil: a
// nil slice reaches PostgreSQL as NULL.
func hiddenKinds(ctx context.Context, db *q.Queries, user uuid.UUID) ([]string, error) {
	rows, err := db.NotificationPrefsOf(ctx, []uuid.UUID{user})
	if err != nil {
		return nil, fmt.Errorf("notification prefs: %w", err)
	}
	stored := make([]Pref, len(rows))
	for i, r := range rows {
		stored[i] = Pref{Category: Category(r.Category), Target: Target(r.Target), Enabled: r.Enabled}
	}
	prefs := NewPrefs(stored)
	hidden := []string{}
	for _, k := range allKinds {
		if !prefs.Enabled(CategoryOf(k), TargetInbox) {
			hidden = append(hidden, string(k))
		}
	}
	return hidden, nil
}

// Inbox lists the issues the person has notifications for, the one with the
// newest notification first. Soft-deleted issues and categories whose inbox
// is off are left out. unreadOnly keeps the issues with an unread notification.
func (s *Service) Inbox(ctx context.Context, user uuid.UUID, unreadOnly bool, a page.Args) (page.Result[InboxItem], error) {
	w, at, issueID, err := inboxWindow(a)
	if err != nil {
		return page.Result[InboxItem]{}, err
	}
	hidden, err := hiddenKinds(ctx, s.q, user)
	if err != nil {
		return page.Result[InboxItem]{}, err
	}
	rows, err := s.q.InboxPage(ctx, q.InboxPageParams{
		UserID: user, HiddenKinds: hidden, UnreadOnly: unreadOnly, AfterAt: at, AfterIssue: issueID, Lim: int32(w.Limit + 1),
	})
	if err != nil {
		return page.Result[InboxItem]{}, fmt.Errorf("inbox: %w", err)
	}
	items := make([]InboxItem, len(rows))
	for i, r := range rows {
		n, err := toNotification(r.ID, r.Kind, r.ActorID, r.Via, r.Data, r.CreatedAt, r.ReadAt)
		if err != nil {
			return page.Result[InboxItem]{}, err
		}
		items[i] = InboxItem{IssueID: r.IssueID, Latest: n, Count: int(r.Total), Unread: int(r.Unread)}
	}
	return page.Finish(items, w, inboxCursor), nil
}

// inboxWindow checks the page arguments (the inbox pages forward only) and
// decodes the cursor, if any.
func inboxWindow(a page.Args) (page.Window, *time.Time, *uuid.UUID, error) {
	a.Last, a.Before = nil, nil
	w, err := a.Window()
	if err != nil || w.Cursor == nil {
		return w, nil, nil, err
	}
	c, err := page.Decode(*w.Cursor, "after")
	if err != nil {
		return w, nil, nil, err
	}
	var t time.Time
	if c.F != inboxCursorField || c.D != "desc" || json.Unmarshal(c.V, &t) != nil {
		return w, nil, nil, kit.Input("after", kit.ReasonInvalidFormat, "invalid cursor")
	}
	return w, &t, &c.ID, nil
}

func inboxCursor(it InboxItem) string {
	v, _ := json.Marshal(it.Latest.CreatedAt)
	return page.Encode(page.Cursor{F: inboxCursorField, D: "desc", V: v, ID: it.IssueID})
}

func toNotification(id uuid.UUID, kind string, actor *uuid.UUID, via *string, data []byte, created time.Time, read *time.Time) (Notification, error) {
	n := Notification{ID: id, Kind: Kind(kind), Actor: actor, Via: via, CreatedAt: created, ReadAt: read}
	var d map[string]string
	if len(data) > 0 {
		if err := json.Unmarshal(data, &d); err != nil {
			return Notification{}, fmt.Errorf("notification data: %w", err)
		}
	}
	text := func(key string) *string {
		if v, ok := d[key]; ok {
			return &v
		}
		return nil
	}
	n.FromState, n.ToState, n.Excerpt = text("from"), text("to"), text("excerpt")
	if due := text("due"); due != nil {
		if t, err := time.Parse(time.DateOnly, *due); err == nil {
			n.DueDate = &t
		}
	}
	return n, nil
}

// UnreadCount is the number of issues with an unread notification in the
// person's inbox.
func (s *Service) UnreadCount(ctx context.Context, user uuid.UUID) (int, error) {
	hidden, err := hiddenKinds(ctx, s.q, user)
	if err != nil {
		return 0, err
	}
	n, err := s.q.InboxUnreadCount(ctx, q.InboxUnreadCountParams{UserID: user, HiddenKinds: hidden})
	if err != nil {
		return 0, fmt.Errorf("inbox unread count: %w", err)
	}
	return int(n), nil
}

// MarkRead marks the notifications of an issue read for the person: those the
// inbox shows. Rows of a category whose inbox is off stay unread, so that the
// email or channel message about them still goes out.
func (s *Service) MarkRead(ctx context.Context, user, issueID uuid.UUID) error {
	return s.changeInbox(ctx, user, &issueID, func(db *q.Queries) error {
		hidden, err := hiddenKinds(ctx, db, user)
		if err != nil {
			return err
		}
		now := s.opts.Now()
		return db.MarkIssueNotificationsRead(ctx, q.MarkIssueNotificationsReadParams{Now: &now, UserID: user, IssueID: issueID, HiddenKinds: hidden})
	})
}

// MarkUnread marks the newest notification of an issue unread for the person.
func (s *Service) MarkUnread(ctx context.Context, user, issueID uuid.UUID) error {
	return s.changeInbox(ctx, user, &issueID, func(db *q.Queries) error {
		hidden, err := hiddenKinds(ctx, db, user)
		if err != nil {
			return err
		}
		return db.MarkLatestNotificationUnread(ctx, q.MarkLatestNotificationUnreadParams{UserID: user, IssueID: issueID, HiddenKinds: hidden})
	})
}

// MarkAllRead marks the notifications the inbox shows read, like MarkRead; those
// of deleted issues stay unread too.
func (s *Service) MarkAllRead(ctx context.Context, user uuid.UUID) error {
	return s.changeInbox(ctx, user, nil, func(db *q.Queries) error {
		hidden, err := hiddenKinds(ctx, db, user)
		if err != nil {
			return err
		}
		now := s.opts.Now()
		return db.MarkAllNotificationsRead(ctx, q.MarkAllNotificationsReadParams{Now: &now, UserID: user, HiddenKinds: hidden})
	})
}

// changeInbox runs a change of the person's inbox and tells their open pages
// about it, in one transaction.
func (s *Service) changeInbox(ctx context.Context, user uuid.UUID, issueID *uuid.UUID, change func(*q.Queries) error) error {
	return kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		if err := change(db); err != nil {
			return fmt.Errorf("change inbox: %w", err)
		}
		if s.opts.Live == nil {
			return nil
		}
		if err := s.opts.Live.Publish(ctx, db, live.Event{Kind: live.KindInbox, Action: "update", IssueID: issueID, UserID: &user}); err != nil {
			return fmt.Errorf("publish inbox event: %w", err)
		}
		return nil
	})
}

// Subscribe makes the person follow an issue by hand.
func (s *Service) Subscribe(ctx context.Context, user, issueID uuid.UUID) error {
	n, err := s.q.FollowIssue(ctx, q.FollowIssueParams{IssueID: issueID, UserID: user, Now: s.opts.Now()})
	if err != nil {
		return fmt.Errorf("follow issue: %w", err)
	}
	if n == 0 {
		return errIssueNotFound
	}
	return nil
}

// Unsubscribe stops the person following an issue. The choice is kept: the
// automatic rules do not make them follow it again.
func (s *Service) Unsubscribe(ctx context.Context, user, issueID uuid.UUID) error {
	n, err := s.q.UnfollowIssue(ctx, q.UnfollowIssueParams{IssueID: issueID, UserID: user, Now: s.opts.Now()})
	if err != nil {
		return fmt.Errorf("unfollow issue: %w", err)
	}
	if n == 0 {
		return errIssueNotFound
	}
	return nil
}

// Subscribed tells for each of the issues whether the person follows it.
func (s *Service) Subscribed(ctx context.Context, user uuid.UUID, issueIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := s.q.FollowedIssues(ctx, q.FollowedIssuesParams{UserID: user, IssueIds: issueIDs})
	if err != nil {
		return nil, fmt.Errorf("followed issues: %w", err)
	}
	out := make(map[uuid.UUID]bool, len(issueIDs))
	for _, id := range issueIDs {
		out[id] = false
	}
	for _, id := range rows {
		out[id] = true
	}
	return out, nil
}

// Settings are a person's choices of where notifications go.
type Settings struct {
	// EmailAvailable is false when the workspace has no email set up.
	EmailAvailable bool
	// Prefs hold the effective value of every category for the inbox, email
	// and each channel of the person.
	Prefs []Pref
}

// Settings returns the person's choices, the defaults filled in.
func (s *Service) Settings(ctx context.Context, user uuid.UUID) (Settings, error) {
	prefs, targets, err := s.prefsAndTargets(ctx, user)
	if err != nil {
		return Settings{}, err
	}
	out := Settings{EmailAvailable: s.opts.EmailEnabled(), Prefs: make([]Pref, 0, len(allCategories)*len(targets))}
	for _, c := range allCategories {
		for _, t := range targets {
			out.Prefs = append(out.Prefs, Pref{Category: c, Target: t, Enabled: prefs.Enabled(c, t)})
		}
	}
	return out, nil
}

// prefsAndTargets loads the person's stored choices and the targets they can
// choose for: the inbox, email and their channels, in that order.
func (s *Service) prefsAndTargets(ctx context.Context, user uuid.UUID) (Prefs, []Target, error) {
	users := []uuid.UUID{user}
	rows, err := s.q.NotificationPrefsOf(ctx, users)
	if err != nil {
		return Prefs{}, nil, fmt.Errorf("notification prefs: %w", err)
	}
	channels, err := s.q.NotificationChannelsOf(ctx, users)
	if err != nil {
		return Prefs{}, nil, fmt.Errorf("notification channels: %w", err)
	}
	stored := make([]Pref, len(rows))
	for i, r := range rows {
		stored[i] = Pref{Category: Category(r.Category), Target: Target(r.Target), Enabled: r.Enabled}
	}
	targets := []Target{TargetInbox, TargetEmail}
	for _, ch := range channels {
		targets = append(targets, Target(ch.ID.String()))
	}
	return NewPrefs(stored), targets, nil
}

// SetPref sets whether a category goes to a target for the person. Only
// choices that differ from the default are stored. The target must be the
// inbox, email or one of the person's channels.
func (s *Service) SetPref(ctx context.Context, user uuid.UUID, c Category, t Target, enabled bool) (Pref, error) {
	if !slices.Contains(allCategories, c) {
		return Pref{}, kit.Input("category", kit.ReasonInvalidFormat, "unknown category")
	}
	_, targets, err := s.prefsAndTargets(ctx, user)
	if err != nil {
		return Pref{}, err
	}
	if !slices.Contains(targets, t) {
		return Pref{}, kit.Input("target", kit.ReasonNotFound, "no such target: use inbox, email or one of your channels")
	}
	if enabled == Default(c, t) {
		err = s.q.DeleteNotificationPref(ctx, q.DeleteNotificationPrefParams{UserID: user, Category: string(c), Target: string(t)})
	} else {
		err = s.q.UpsertNotificationPref(ctx, q.UpsertNotificationPrefParams{UserID: user, Category: string(c), Target: string(t), Enabled: enabled})
	}
	if err != nil {
		return Pref{}, fmt.Errorf("set notification pref: %w", err)
	}
	return Pref{Category: c, Target: t, Enabled: enabled}, nil
}
