package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
)

var _ event.Emitter = (*Service)(nil)

// subject is what the notifications of one change point to.
type subject struct {
	issueID   uuid.UUID
	commentID *uuid.UUID
	// excerpt is the start of the comment, for changes of a comment.
	excerpt string
}

// Emit subscribes people to the issue a change concerns and notifies those
// the change is for, in the change's transaction. It implements
// event.Emitter; an error must fail the change so that no notification is
// lost.
func (s *Service) Emit(ctx context.Context, tx pgx.Tx, c event.Change) error {
	db := s.q.WithTx(tx)
	r, subj, err := rulesFor(ctx, db, c)
	if err != nil || r.empty() {
		return err
	}
	now := c.At
	if now.IsZero() {
		now = s.opts.Now()
	}
	// Everyone the change may subscribe or notify is checked against the
	// issue's project: who cannot see it is neither subscribed nor told, the
	// former assignee of an issue they lost sight of included.
	projectID, err := db.NotifyIssueProject(ctx, subj.issueID)
	if err != nil {
		return fmt.Errorf("issue project: %w", err)
	}
	named := make([]uuid.UUID, 0, len(r.subscribe)+len(r.direct))
	for _, sub := range r.subscribe {
		named = append(named, sub.user)
	}
	for _, d := range r.direct {
		named = append(named, d.user)
	}
	seeing := map[uuid.UUID]bool{}
	if err := addWhoCanSee(ctx, db, projectID, seeing, named); err != nil {
		return err
	}
	if err := subscribe(ctx, db, subj.issueID, slices.DeleteFunc(slices.Clone(r.subscribe), func(sub subscription) bool {
		return !seeing[sub.user]
	}), now); err != nil {
		return err
	}
	var followers []uuid.UUID
	if r.followers != "" {
		if followers, err = db.IssueFollowers(ctx, subj.issueID); err != nil {
			return fmt.Errorf("issue followers: %w", err)
		}
		if err := addWhoCanSee(ctx, db, projectID, seeing, followers); err != nil {
			return err
		}
	}
	people := map[uuid.UUID]bool{}
	for _, d := range r.direct {
		people[d.user] = true
	}
	for _, u := range followers {
		people[u] = true
	}
	delete(people, c.ActorID)
	if len(people) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(people))
	for u := range people {
		ids = append(ids, u)
	}
	activeIDs, err := db.ActiveUserIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("active users: %w", err)
	}
	reaches, err := s.reaches(ctx, db, activeIDs)
	if err != nil {
		return err
	}
	active := make(map[uuid.UUID]bool, len(activeIDs))
	for _, u := range activeIDs {
		active[u] = true
	}
	chosen := choose(r, audience{
		actor: c.ActorID, followers: followers, active: active,
		canSee: func(user uuid.UUID) bool { return seeing[user] },
		wants:  func(user uuid.UUID, cat Category) bool { return reaches[user].wants(cat) },
	})
	if len(chosen) == 0 {
		return nil
	}
	data, err := details(ctx, db, r, subj, chosen)
	if err != nil {
		return err
	}
	via := live.OriginFrom(ctx).Via
	actor := &c.ActorID
	if c.ActorID == uuid.Nil {
		actor = nil
	}
	return s.store(ctx, tx, db, stored{
		issueID: subj.issueID, commentID: subj.commentID, actor: actor, via: &via, at: now,
		chosen: chosen, reaches: reaches, data: data,
	})
}

// stored is a set of notifications to insert for one issue.
type stored struct {
	issueID   uuid.UUID
	commentID *uuid.UUID
	// actor and via are nil for events nobody caused, such as due dates.
	actor *uuid.UUID
	via   *string
	at    time.Time
	// chosen are the recipients; data holds the details of each kind.
	chosen  []candidate
	reaches map[uuid.UUID]reach
	data    map[Kind][]byte
}

// store inserts the notifications in tx: ones for people who get the category
// only in the inbox count as handed over at once, the others wait for a batch,
// which is scheduled; each recipient's open pages are told.
//
// Recipients go in user id order: scheduling a batch locks its job row until
// commit, so two changes scheduling the same people in opposite orders would
// deadlock.
func (s *Service) store(ctx context.Context, tx pgx.Tx, db *q.Queries, st stored) error {
	chosen := slices.Clone(st.chosen)
	slices.SortStableFunc(chosen, func(a, b candidate) int { return bytes.Compare(a.user[:], b.user[:]) })
	for _, n := range chosen {
		elsewhere := st.reaches[n.user].elsewhere(CategoryOf(n.kind))
		var dispatched *time.Time
		if !elsewhere {
			dispatched = &st.at
		}
		if err := db.InsertNotification(ctx, q.InsertNotificationParams{
			UserID: n.user, IssueID: st.issueID, CommentID: st.commentID, Kind: string(n.kind),
			ActorID: st.actor, Via: st.via, Data: st.data[n.kind], CreatedAt: st.at, DispatchedAt: dispatched,
		}); err != nil {
			return fmt.Errorf("insert notification: %w", err)
		}
		if s.opts.Live != nil {
			recipient := n.user
			if err := s.opts.Live.Publish(ctx, db, live.Event{
				Kind: live.KindInbox, Action: "create", IssueID: &st.issueID, UserID: &recipient,
			}); err != nil {
				return fmt.Errorf("publish inbox event: %w", err)
			}
		}
		if elsewhere && s.opts.Batch != nil {
			if err := s.opts.Batch.Schedule(ctx, tx, n.user); err != nil {
				return fmt.Errorf("schedule batch: %w", err)
			}
		}
	}
	return nil
}

// rulesFor reads what a change asks for; changes that notify nobody give
// empty rules.
func rulesFor(ctx context.Context, db *q.Queries, c event.Change) (rules, subject, error) {
	switch {
	case c.Resource == event.Issue && c.Action == event.Create:
		row, err := db.NotifyIssue(ctx, c.EntityID)
		if err != nil {
			return rules{}, subject{}, fmt.Errorf("notify issue: %w", err)
		}
		return issueCreated(row.CreatorID, row.AssigneeID, row.Description), subject{issueID: c.EntityID}, nil
	case c.Resource == event.Issue && c.Action == event.Update:
		return issueUpdated(c.Diff, c.Cause), subject{issueID: c.EntityID}, nil
	case c.Resource == event.Comment && (c.Action == event.Create || c.Action == event.Update):
		var r rules
		if c.Action == event.Update {
			// Most edits mention nobody new: the comment is not read then.
			if r = commentUpdated(c.Diff); r.empty() {
				return r, subject{}, nil
			}
		}
		row, err := db.NotifyComment(ctx, c.EntityID)
		if err != nil {
			return rules{}, subject{}, fmt.Errorf("notify comment: %w", err)
		}
		if c.Action == event.Create {
			r = commentCreated(row.AuthorID, row.Body)
		}
		id := c.EntityID
		return r, subject{issueID: row.IssueID, commentID: &id, excerpt: excerpt(row.Body)}, nil
	}
	return rules{}, subject{}, nil
}

// subscribe subscribes people to an issue, each once with the first reason
// asked for.
func subscribe(ctx context.Context, db *q.Queries, issueID uuid.UUID, subs []subscription, now time.Time) error {
	seen := map[uuid.UUID]bool{}
	var users []uuid.UUID
	var reasons []string
	for _, sub := range subs {
		if seen[sub.user] {
			continue
		}
		seen[sub.user] = true
		users = append(users, sub.user)
		reasons = append(reasons, sub.reason)
	}
	if len(users) == 0 {
		return nil
	}
	if err := db.SubscribeToIssue(ctx, q.SubscribeToIssueParams{IssueID: issueID, Now: now, UserIds: users, Reasons: reasons}); err != nil {
		return fmt.Errorf("subscribe to issue: %w", err)
	}
	return nil
}

// reaches loads where each person can get notifications.
func (s *Service) reaches(ctx context.Context, db *q.Queries, users []uuid.UUID) (map[uuid.UUID]reach, error) {
	out := make(map[uuid.UUID]reach, len(users))
	if len(users) == 0 {
		return out, nil
	}
	prefRows, err := db.NotificationPrefsOf(ctx, users)
	if err != nil {
		return nil, fmt.Errorf("notification prefs: %w", err)
	}
	channelRows, err := db.NotificationChannelsOf(ctx, users)
	if err != nil {
		return nil, fmt.Errorf("notification channels: %w", err)
	}
	stored := map[uuid.UUID][]Pref{}
	for _, p := range prefRows {
		stored[p.UserID] = append(stored[p.UserID], Pref{Category: Category(p.Category), Target: Target(p.Target), Enabled: p.Enabled})
	}
	channels := map[uuid.UUID][]Target{}
	for _, ch := range channelRows {
		channels[ch.UserID] = append(channels[ch.UserID], Target(ch.ID.String()))
	}
	email := s.opts.EmailEnabled()
	for _, u := range users {
		out[u] = reach{prefs: NewPrefs(stored[u]), email: email, channels: channels[u]}
	}
	return out, nil
}

// details builds the kind-specific details of the chosen notifications.
func details(ctx context.Context, db *q.Queries, r rules, subj subject, chosen []candidate) (map[Kind][]byte, error) {
	byKind := map[Kind]map[string]string{}
	for _, n := range chosen {
		if _, ok := byKind[n.kind]; ok {
			continue
		}
		d := map[string]string{}
		switch {
		case n.kind == KindState:
			states, err := db.ListStatesByIDs(ctx, q.ListStatesByIDsParams{Ids: []uuid.UUID{r.stateFrom, r.stateTo}, SeesAll: true})
			if err != nil {
				return nil, fmt.Errorf("state names: %w", err)
			}
			for _, st := range states {
				switch st.ID {
				case r.stateFrom:
					d["from"] = st.Name
				case r.stateTo:
					d["to"] = st.Name
				}
			}
		case subj.commentID != nil:
			d["excerpt"] = subj.excerpt
		}
		byKind[n.kind] = d
	}
	out := make(map[Kind][]byte, len(byKind))
	for k, d := range byKind {
		b, err := json.Marshal(d)
		if err != nil {
			return nil, fmt.Errorf("encode notification data: %w", err)
		}
		out[k] = b
	}
	return out, nil
}

// addWhoCanSee records in seeing, for each of users it does not know yet,
// whether they can see the project now.
func addWhoCanSee(ctx context.Context, db *q.Queries, projectID uuid.UUID, seeing map[uuid.UUID]bool, users []uuid.UUID) error {
	var unknown []uuid.UUID
	asked := map[uuid.UUID]bool{}
	for _, u := range users {
		if _, ok := seeing[u]; !ok && !asked[u] {
			asked[u] = true
			unknown = append(unknown, u)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	got, err := access.UsersWhoCanSee(ctx, db, projectID, unknown)
	if err != nil {
		return fmt.Errorf("users who can see: %w", err)
	}
	maps.Copy(seeing, got)
	return nil
}
