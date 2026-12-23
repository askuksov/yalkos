package native

import (
	"context"
	"strings"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/notify/channel"
)

// Notification is the GraphQL Notification; its actor resolves through the
// user loader.
type Notification struct {
	ID        string
	Kind      NotificationKind
	Via       *string
	FromState *string
	ToState   *string
	Excerpt   *string
	DueDate   *Date
	CreatedAt time.Time
	ReadAt    *time.Time

	actorID *uuid.UUID
}

// InboxItem is the GraphQL InboxItem; its issue resolves through the issue
// loader.
type InboxItem struct {
	Latest      *Notification
	UnreadCount int
	Count       int

	issueID uuid.UUID
}

func notificationOut(n notification.Notification) *Notification {
	out := &Notification{
		ID: n.ID.String(), Kind: NotificationKind(strings.ToUpper(string(n.Kind))), Via: n.Via,
		FromState: n.FromState, ToState: n.ToState, Excerpt: n.Excerpt, CreatedAt: n.CreatedAt, ReadAt: n.ReadAt,
		actorID: n.Actor,
	}
	if n.DueDate != nil {
		d := Date(*n.DueDate)
		out.DueDate = &d
	}
	return out
}

func inboxConnOut(res page.Result[notification.InboxItem]) *InboxConnection {
	conn := &InboxConnection{Nodes: make([]InboxItem, 0, len(res.Items)), PageInfo: pageInfoOut(res.Info)}
	for _, it := range res.Items {
		conn.Nodes = append(conn.Nodes, InboxItem{
			Latest: notificationOut(it.Latest), UnreadCount: it.Unread, Count: it.Count, issueID: it.IssueID,
		})
	}
	return conn
}

func notificationPrefOut(p notification.Pref) *NotificationPref {
	return &NotificationPref{
		Category: NotificationCategory(strings.ToUpper(string(p.Category))), Target: string(p.Target), Enabled: p.Enabled,
	}
}

func channelOut(c notification.Channel) *NotificationChannel {
	return &NotificationChannel{
		ID: c.ID.String(), Kind: NotificationChannelKind(strings.ToUpper(string(c.Kind))), Name: c.Name, Target: c.Target,
		LastSuccessAt: c.LastSuccessAt, LastErrorAt: c.LastErrorAt, LastError: c.LastError, CreatedAt: c.CreatedAt,
	}
}

func channelKindIn(k NotificationChannelKind) channel.Kind {
	return channel.Kind(strings.ToLower(string(k)))
}

// stringOf reads an optional text input: empty when omitted or null.
func stringOf(o graphql.Omittable[*string]) string {
	if v := o.Value(); v != nil {
		return *v
	}
	return ""
}

func notificationCategoryIn(c NotificationCategory) notification.Category {
	return notification.Category(strings.ToLower(string(c)))
}

// changeInbox runs a change of the viewer's inbox for one issue.
func (r *mutationResolver) changeInbox(ctx context.Context, issueID string, change func(ctx context.Context, user, issue uuid.UUID) error) (bool, error) {
	a, err := actor(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID("issueId", issueID)
	if err != nil {
		return false, err
	}
	if err := change(ctx, a.User.ID, id); err != nil {
		return false, err
	}
	return true, nil
}

// followIssue follows or unfollows an issue for the viewer and returns it.
func (r *mutationResolver) followIssue(ctx context.Context, issueID string, change func(ctx context.Context, user, issue uuid.UUID) error) (*Issue, error) {
	a, err := actor(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID("issueId", issueID)
	if err != nil {
		return nil, err
	}
	if err := change(ctx, a.User.ID, id); err != nil {
		return nil, err
	}
	i, err := r.Issues.Get(ctx, id.String())
	if err != nil {
		return nil, err
	}
	return issueOut(i), nil
}
