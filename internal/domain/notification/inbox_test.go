package notification_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/live"
)

var inboxBase = time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)

// addNote stores a notification for user at inboxBase+offset seconds.
func (e env) addNote(t *testing.T, user account.User, issueID uuid.UUID, kind notification.Kind, offset int, read bool) uuid.UUID {
	t.Helper()
	at := inboxBase.Add(time.Duration(offset) * time.Second)
	var readAt *time.Time
	if read {
		readAt = &at
	}
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO notifications (user_id, issue_id, kind, actor_id, via, data, created_at, read_at)
		VALUES ($1, $2, $3, $4, 'web', '{}', $5, $6) RETURNING id`, user.ID, issueID, string(kind), e.c.ID, at, readAt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e env) inbox(t *testing.T, user account.User, unreadOnly bool, a page.Args) page.Result[notification.InboxItem] {
	t.Helper()
	res, err := e.svc.Inbox(context.Background(), user.ID, unreadOnly, a)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (e env) unread(t *testing.T, user account.User) int {
	t.Helper()
	n, err := e.svc.UnreadCount(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func issueIDs(items []notification.InboxItem) []uuid.UUID {
	out := make([]uuid.UUID, len(items))
	for i, it := range items {
		out[i] = it.IssueID
	}
	return out
}

func TestInboxGroupsByIssue(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	x := e.create(ctx, t, e.a, issue.CreateInput{Title: "x"})
	y := e.create(ctx, t, e.a, issue.CreateInput{Title: "y"})
	e.addNote(t, e.b, x.ID, notification.KindAssigned, 0, false)
	e.addNote(t, e.b, x.ID, notification.KindComment, 1, false)
	newest := e.addNote(t, e.b, x.ID, notification.KindState, 2, false)
	e.addNote(t, e.b, y.ID, notification.KindComment, 3, false)

	res := e.inbox(t, e.b, false, page.Args{})
	if got, want := issueIDs(res.Items), []uuid.UUID{y.ID, x.ID}; !slices.Equal(got, want) {
		t.Fatalf("issues = %v, want [y x]", got)
	}
	gx := res.Items[1]
	if gx.Count != 3 || gx.Unread != 3 || gx.Latest.ID != newest || gx.Latest.Kind != notification.KindState {
		t.Errorf("x = %+v, want count 3, unread 3, latest the state notification", gx)
	}
	if gy := res.Items[0]; gy.Count != 1 || gy.Unread != 1 {
		t.Errorf("y = %+v, want count 1, unread 1", gy)
	}
	if got := e.unread(t, e.b); got != 2 {
		t.Errorf("unread count = %d, want 2 (issues, not notifications)", got)
	}
}

func TestInboxLatestDetails(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	x := e.create(ctx, t, e.a, issue.CreateInput{})
	if _, err := e.pool.Exec(ctx, `INSERT INTO notifications (user_id, issue_id, kind, actor_id, via, data, created_at)
		VALUES ($1, $2, 'state', $3, 'mcp', '{"from":"Todo","to":"Done"}', $4)`, e.b.ID, x.ID, e.a.ID, inboxBase); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO notifications (user_id, issue_id, kind, data, created_at)
		VALUES ($1, $2, 'overdue', '{"due":"2026-01-31"}', $3)`, e.b.ID, x.ID, inboxBase.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO notifications (user_id, issue_id, kind, actor_id, data, created_at)
		VALUES ($1, $2, 'comment', $3, '{"excerpt":"hello"}', $4)`, e.c.ID, x.ID, e.a.ID, inboxBase); err != nil {
		t.Fatal(err)
	}

	got := e.inbox(t, e.b, false, page.Args{}).Items[0].Latest
	if got.Kind != notification.KindOverdue || got.Actor != nil || got.DueDate == nil || got.DueDate.Format(time.DateOnly) != "2026-01-31" {
		t.Errorf("due notification = %+v", got)
	}
	// The earlier one, read through the unread filter off: details decode.
	if _, err := e.pool.Exec(ctx, `DELETE FROM notifications WHERE kind = 'overdue'`); err != nil {
		t.Fatal(err)
	}
	got = e.inbox(t, e.b, false, page.Args{}).Items[0].Latest
	if got.Kind != notification.KindState || got.FromState == nil || *got.FromState != "Todo" || *got.ToState != "Done" ||
		got.Via == nil || *got.Via != "mcp" || got.Actor == nil || *got.Actor != e.a.ID {
		t.Errorf("state notification = %+v", got)
	}
	cm := e.inbox(t, e.c, false, page.Args{}).Items[0].Latest
	if cm.Excerpt == nil || *cm.Excerpt != "hello" {
		t.Errorf("comment notification = %+v", cm)
	}
}

func TestInboxHidesDeletedIssues(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	x := e.create(ctx, t, e.a, issue.CreateInput{Title: "x"})
	y := e.create(ctx, t, e.a, issue.CreateInput{Title: "y"})
	e.addNote(t, e.b, x.ID, notification.KindComment, 0, false)
	e.addNote(t, e.b, y.ID, notification.KindComment, 1, false)

	if err := e.issues.Delete(ctx, e.a, x.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := issueIDs(e.inbox(t, e.b, false, page.Args{}).Items), []uuid.UUID{y.ID}; !slices.Equal(got, want) {
		t.Errorf("issues after delete = %v, want [y]", got)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("unread count after delete = %d, want 1", got)
	}

	if _, err := e.pool.Exec(ctx, `UPDATE issues SET deleted_at = NULL WHERE id = $1`, x.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := issueIDs(e.inbox(t, e.b, false, page.Args{}).Items), []uuid.UUID{y.ID, x.ID}; !slices.Equal(got, want) {
		t.Errorf("issues after restore = %v, want [y x]", got)
	}
	if got := e.unread(t, e.b); got != 2 {
		t.Errorf("unread count after restore = %d, want 2", got)
	}
}

func TestInboxUnreadOnly(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	x := e.create(ctx, t, e.a, issue.CreateInput{Title: "x"})
	y := e.create(ctx, t, e.a, issue.CreateInput{Title: "y"})
	e.addNote(t, e.b, x.ID, notification.KindComment, 0, false)
	e.addNote(t, e.b, x.ID, notification.KindComment, 1, true)
	e.addNote(t, e.b, y.ID, notification.KindComment, 2, true)

	res := e.inbox(t, e.b, true, page.Args{})
	if got, want := issueIDs(res.Items), []uuid.UUID{x.ID}; !slices.Equal(got, want) {
		t.Fatalf("unread issues = %v, want [x]", got)
	}
	// The counts are of the issue, not of the filter; the newest is read.
	if it := res.Items[0]; it.Count != 2 || it.Unread != 1 || it.Latest.ReadAt == nil {
		t.Errorf("x = %+v, want count 2, unread 1, newest read", it)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("unread count = %d, want 1", got)
	}
}

func TestMarkReadUnreadAll(t *testing.T) {
	e := newEnv(t, notification.Options{})
	pub := &published{}
	e.svc.SetLive(pub)
	ctx := context.Background()
	x := e.create(ctx, t, e.a, issue.CreateInput{Title: "x"})
	y := e.create(ctx, t, e.a, issue.CreateInput{Title: "y"})
	e.addNote(t, e.b, x.ID, notification.KindComment, 0, false)
	e.addNote(t, e.b, x.ID, notification.KindComment, 1, false)
	e.addNote(t, e.b, y.ID, notification.KindComment, 2, false)
	e.addNote(t, e.d, x.ID, notification.KindComment, 3, false)

	inboxEvents := func(want int, what string, issueID *uuid.UUID) {
		t.Helper()
		var got []live.Event
		for _, ev := range pub.inbox() {
			if ev.Kind == live.KindInbox {
				got = append(got, ev)
			}
		}
		if len(got) != want {
			t.Fatalf("%s: %d inbox events, want %d", what, len(got), want)
		}
		last := got[len(got)-1]
		if last.UserID == nil || *last.UserID != e.b.ID {
			t.Errorf("%s: event for %v, want b", what, last.UserID)
		}
		if (issueID == nil) != (last.IssueID == nil) || (issueID != nil && *last.IssueID != *issueID) {
			t.Errorf("%s: event issue = %v, want %v", what, last.IssueID, issueID)
		}
	}
	itemOf := func(user account.User, id uuid.UUID) notification.InboxItem {
		t.Helper()
		for _, it := range e.inbox(t, user, false, page.Args{}).Items {
			if it.IssueID == id {
				return it
			}
		}
		t.Fatalf("issue %v not in the inbox of %v", id, user.Name)
		return notification.InboxItem{}
	}

	if err := e.svc.MarkRead(ctx, e.b.ID, x.ID); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(e.b, x.ID); it.Unread != 0 || it.Count != 2 {
		t.Errorf("x after read = %+v, want unread 0, count 2", it)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("unread count after read = %d, want 1", got)
	}
	inboxEvents(1, "read", &x.ID)

	if err := e.svc.MarkUnread(ctx, e.b.ID, x.ID); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(e.b, x.ID); it.Unread != 1 || it.Latest.ReadAt != nil {
		t.Errorf("x after unread = %+v, want only the newest unread", it)
	}
	if got := e.unread(t, e.b); got != 2 {
		t.Errorf("unread count after unread = %d, want 2", got)
	}
	inboxEvents(2, "unread", &x.ID)

	if err := e.svc.MarkAllRead(ctx, e.b.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.unread(t, e.b); got != 0 {
		t.Errorf("unread count after all read = %d, want 0", got)
	}
	inboxEvents(3, "all read", nil)

	// Nobody else's notifications changed.
	if got := e.unread(t, e.d); got != 1 {
		t.Errorf("d unread count = %d, want 1", got)
	}
}

func TestInboxPagination(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	var want []uuid.UUID
	for i := range 60 {
		is := e.create(ctx, t, e.a, issue.CreateInput{})
		e.addNote(t, e.b, is.ID, notification.KindComment, i, false)
		want = append([]uuid.UUID{is.ID}, want...)
	}

	first := e.inbox(t, e.b, false, page.Args{})
	if len(first.Items) != 50 || !first.Info.HasNext || first.Info.End == nil {
		t.Fatalf("first page = %d items, hasNext %v, end %v; want 50, true", len(first.Items), first.Info.HasNext, first.Info.End)
	}
	second := e.inbox(t, e.b, false, page.Args{After: first.Info.End})
	if len(second.Items) != 10 || second.Info.HasNext {
		t.Fatalf("second page = %d items, hasNext %v; want 10, false", len(second.Items), second.Info.HasNext)
	}
	if got := append(issueIDs(first.Items), issueIDs(second.Items)...); !slices.Equal(got, want) {
		t.Errorf("pages in order = %v, want newest first without gaps or repeats", got)
	}

	bad := "not-a-cursor"
	if _, err := e.svc.Inbox(ctx, e.b.ID, false, page.Args{After: &bad}); err == nil {
		t.Error("a malformed cursor is accepted")
	}
}

func TestInboxSameTimeKeepsOrderAcrossPages(t *testing.T) {
	// Issues whose newest notification has the same time page by issue id.
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	for range 5 {
		is := e.create(ctx, t, e.a, issue.CreateInput{})
		e.addNote(t, e.b, is.ID, notification.KindComment, 0, false)
	}
	two := 2
	var seen []uuid.UUID
	var after *string
	for range 3 {
		res := e.inbox(t, e.b, false, page.Args{First: &two, After: after})
		seen = append(seen, issueIDs(res.Items)...)
		after = res.Info.End
	}
	unique := map[uuid.UUID]bool{}
	for _, id := range seen {
		unique[id] = true
	}
	if len(seen) != 5 || len(unique) != 5 {
		t.Errorf("pages = %v, want the five issues once each", seen)
	}
}

func TestFollowUnfollow(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	subscribed := func(u account.User) bool {
		t.Helper()
		got, err := e.svc.Subscribed(ctx, u.ID, []uuid.UUID{is.ID})
		if err != nil {
			t.Fatal(err)
		}
		return got[is.ID]
	}
	if subscribed(e.b) {
		t.Fatal("b follows a new issue")
	}
	if err := e.svc.Subscribe(ctx, e.b.ID, is.ID); err != nil {
		t.Fatal(err)
	}
	if !subscribed(e.b) {
		t.Error("b does not follow after Subscribe")
	}
	var reason string
	if err := e.pool.QueryRow(ctx, `SELECT reason FROM issue_subscriptions WHERE issue_id = $1 AND user_id = $2`, is.ID, e.b.ID).Scan(&reason); err != nil || reason != "manual" {
		t.Errorf("reason = %q (%v), want manual", reason, err)
	}

	// While following, a comment of someone else notifies b.
	if _, err := e.comments.Create(ctx, e.c, is.ID, "first", nil); err != nil {
		t.Fatal(err)
	}
	if got := kinds(notes(t, e.pool, is.ID))[e.b.ID]; !slices.Equal(got, []notification.Kind{notification.KindComment}) {
		t.Fatalf("b got %v while following, want [comment]", got)
	}

	if err := e.svc.Unsubscribe(ctx, e.b.ID, is.ID); err != nil {
		t.Fatal(err)
	}
	if subscribed(e.b) {
		t.Error("b follows after Unsubscribe")
	}
	var rows int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM issue_subscriptions WHERE issue_id = $1 AND user_id = $2 AND NOT subscribed`, is.ID, e.b.ID).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("unfollow rows = %d (%v), want the row kept with subscribed false", rows, err)
	}
	if _, err := e.comments.Create(ctx, e.c, is.ID, "second", nil); err != nil {
		t.Fatal(err)
	}
	if got := kinds(notes(t, e.pool, is.ID))[e.b.ID]; len(got) != 1 {
		t.Errorf("b got %v after unfollowing, want no new comment notification", got)
	}

	// Unfollowing an issue never followed records the choice too.
	if err := e.svc.Unsubscribe(ctx, e.d.ID, is.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.comments.Create(ctx, e.c, is.ID, "third", nil); err != nil {
		t.Fatal(err)
	}
	if got := kinds(notes(t, e.pool, is.ID))[e.d.ID]; len(got) != 0 {
		t.Errorf("d got %v, want nothing", got)
	}

	// A missing or deleted issue cannot be followed.
	if err := e.svc.Subscribe(ctx, e.b.ID, uuid.New()); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("Subscribe(missing) = %v, want not found", err)
	}
	if err := e.issues.Delete(ctx, e.a, is.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Unsubscribe(ctx, e.b.ID, is.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("Unsubscribe(deleted) = %v, want not found", err)
	}
}

func TestSettingsDefaultsAndOverride(t *testing.T) {
	e := newEnv(t, notification.Options{EmailEnabled: func() bool { return true }})
	ctx := context.Background()
	prefs := func() map[[2]string]bool {
		t.Helper()
		s, err := e.svc.Settings(ctx, e.a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !s.EmailAvailable {
			t.Error("email is not available, want available")
		}
		out := map[[2]string]bool{}
		for _, p := range s.Prefs {
			out[[2]string{string(p.Category), string(p.Target)}] = p.Enabled
		}
		if len(out) != len(s.Prefs) {
			t.Errorf("settings repeat a category and target: %+v", s.Prefs)
		}
		return out
	}

	got := prefs()
	if len(got) != 10 {
		t.Fatalf("fresh user has %d prefs, want 5 categories x (inbox, email)", len(got))
	}
	for _, c := range []notification.Category{notification.CategoryAssignments, notification.CategoryMentions, notification.CategoryComments, notification.CategoryStates, notification.CategoryDueDates} {
		for _, tg := range []notification.Target{notification.TargetInbox, notification.TargetEmail} {
			if got[[2]string{string(c), string(tg)}] != notification.Default(c, tg) {
				t.Errorf("%s/%s = %v, want the default %v", c, tg, got[[2]string{string(c), string(tg)}], notification.Default(c, tg))
			}
		}
	}

	// A channel adds a target for every category, on by the defaults.
	ch := e.channel(t, e.a)
	if got = prefs(); len(got) != 15 || !got[[2]string{"mentions", string(ch)}] || got[[2]string{"comments", string(ch)}] {
		t.Errorf("with a channel: %d prefs, mentions %v, comments %v", len(got), got[[2]string{"mentions", string(ch)}], got[[2]string{"comments", string(ch)}])
	}

	p, err := e.svc.SetPref(ctx, e.a.ID, notification.CategoryComments, notification.TargetEmail, true)
	if err != nil || !p.Enabled || p.Category != notification.CategoryComments || p.Target != notification.TargetEmail {
		t.Fatalf("SetPref = %+v, %v", p, err)
	}
	if _, err := e.svc.SetPref(ctx, e.a.ID, notification.CategoryComments, ch, true); err != nil {
		t.Fatal(err)
	}
	if got = prefs(); !got[[2]string{"comments", "email"}] || !got[[2]string{"comments", string(ch)}] {
		t.Errorf("overrides not reflected: %v", got)
	}
	if count(t, e.pool, "notification_prefs") != 2 {
		t.Errorf("stored prefs = %d, want the 2 that differ from the default", count(t, e.pool, "notification_prefs"))
	}

	// Back to the default: nothing is stored for it.
	if _, err := e.svc.SetPref(ctx, e.a.ID, notification.CategoryComments, notification.TargetEmail, false); err != nil {
		t.Fatal(err)
	}
	if got = prefs(); got[[2]string{"comments", "email"}] || count(t, e.pool, "notification_prefs") != 1 {
		t.Errorf("after reset: comments/email %v, stored %d", got[[2]string{"comments", "email"}], count(t, e.pool, "notification_prefs"))
	}

	// Someone else's channel, an unknown target and an unknown category.
	foreign := e.channel(t, e.b)
	for _, target := range []notification.Target{foreign, "sms", ""} {
		_, err := e.svc.SetPref(ctx, e.a.ID, notification.CategoryStates, target, true)
		var in *kit.InputError
		if !errors.As(err, &in) || in.Field != "target" {
			t.Errorf("SetPref(target %q) = %v, want an input error on target", target, err)
		}
	}
	if _, err := e.svc.SetPref(ctx, e.a.ID, "likes", notification.TargetInbox, true); err == nil {
		t.Error("an unknown category is accepted")
	}
}

func TestSettingsEmailUnavailable(t *testing.T) {
	e := newEnv(t, notification.Options{})
	s, err := e.svc.Settings(context.Background(), e.a.ID)
	if err != nil || s.EmailAvailable {
		t.Errorf("Settings = %+v, %v; want email unavailable", s, err)
	}
}

func TestInboxIsPerViewer(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	x := e.create(ctx, t, e.a, issue.CreateInput{Title: "x"})
	e.addNote(t, e.b, x.ID, notification.KindComment, 0, false)

	if got := e.inbox(t, e.d, false, page.Args{}).Items; len(got) != 0 {
		t.Errorf("d sees %+v, want nothing", got)
	}
	if got := e.unread(t, e.d); got != 0 {
		t.Errorf("d unread count = %d, want 0", got)
	}
	// d cannot change b's inbox either.
	if err := e.svc.MarkRead(ctx, e.d.ID, x.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.MarkAllRead(ctx, e.d.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("b unread count = %d after d marked read, want 1", got)
	}
}

func TestInboxHidesCategoryWithInboxOff(t *testing.T) {
	// A notification exists for a category whose inbox is off when email is on:
	// it stays out of the list and the counts.
	e := newEnv(t, notification.Options{EmailEnabled: func() bool { return true }})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})
	if err := e.svc.Subscribe(ctx, e.b.ID, is.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetPref(ctx, e.b.ID, notification.CategoryComments, notification.TargetEmail, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetPref(ctx, e.b.ID, notification.CategoryComments, notification.TargetInbox, false); err != nil {
		t.Fatal(err)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Fatalf("unread count before = %d, want 1 (the assignment)", got)
	}

	other := e.create(ctx, t, e.a, issue.CreateInput{})
	if err := e.svc.Subscribe(ctx, e.b.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.comments.Create(ctx, e.a, other.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if got := kinds(notes(t, e.pool, other.ID))[e.b.ID]; !slices.Equal(got, []notification.Kind{notification.KindComment}) {
		t.Fatalf("b got %v, want the comment notification to exist for email", got)
	}

	res := e.inbox(t, e.b, false, page.Args{})
	if got, want := issueIDs(res.Items), []uuid.UUID{is.ID}; !slices.Equal(got, want) {
		t.Errorf("inbox = %v, want only the assigned issue", got)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("unread count after the comment = %d, want unchanged 1", got)
	}
	if got := e.inbox(t, e.b, true, page.Args{}).Items; len(got) != 1 {
		t.Errorf("unread inbox = %d items, want 1", len(got))
	}

	// Reading an issue leaves its hidden notification unread: the email about
	// it is still due.
	if err := e.svc.MarkRead(ctx, e.b.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.readAt(t, e.b, other.ID); got != nil {
		t.Errorf("hidden notification read_at = %v after MarkRead, want NULL", got)
	}
	// Marking the issue's newest notification unread never picks a hidden one.
	if err := e.svc.MarkUnread(ctx, e.b.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("unread count after mark unread of a hidden-only issue = %d, want 1", got)
	}
}

// readAt is the read_at of the person's only notification on the issue.
func (e env) readAt(t *testing.T, user account.User, issueID uuid.UUID) *time.Time {
	t.Helper()
	var at *time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT read_at FROM notifications WHERE user_id = $1 AND issue_id = $2`, user.ID, issueID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestMarkReadLeavesHiddenAndDeletedUnread(t *testing.T) {
	e := newEnv(t, notification.Options{EmailEnabled: func() bool { return true }})
	ctx := context.Background()
	shown := e.create(ctx, t, e.a, issue.CreateInput{Title: "shown"})
	hidden := e.create(ctx, t, e.a, issue.CreateInput{Title: "hidden"})
	deleted := e.create(ctx, t, e.a, issue.CreateInput{Title: "deleted"})
	e.addNote(t, e.b, shown.ID, notification.KindState, 0, false)
	e.addNote(t, e.b, hidden.ID, notification.KindComment, 1, false)
	e.addNote(t, e.b, deleted.ID, notification.KindState, 2, false)
	if _, err := e.svc.SetPref(ctx, e.b.ID, notification.CategoryComments, notification.TargetEmail, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetPref(ctx, e.b.ID, notification.CategoryComments, notification.TargetInbox, false); err != nil {
		t.Fatal(err)
	}
	if err := e.issues.Delete(ctx, e.a, deleted.ID); err != nil {
		t.Fatal(err)
	}

	// Opening an issue with a hidden-only notification reads nothing.
	if err := e.svc.MarkRead(ctx, e.b.ID, hidden.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.readAt(t, e.b, hidden.ID); got != nil {
		t.Errorf("hidden read_at = %v after MarkRead, want NULL", got)
	}

	// Read all reads what is shown and nothing else.
	if err := e.svc.MarkAllRead(ctx, e.b.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.readAt(t, e.b, shown.ID); got == nil {
		t.Error("shown notification is unread after MarkAllRead")
	}
	if got := e.readAt(t, e.b, hidden.ID); got != nil {
		t.Errorf("hidden read_at = %v after MarkAllRead, want NULL", got)
	}
	if got := e.readAt(t, e.b, deleted.ID); got != nil {
		t.Errorf("deleted-issue read_at = %v after MarkAllRead, want NULL", got)
	}

	// Restored, the issue is back with its notification still unread.
	if _, err := e.pool.Exec(ctx, `UPDATE issues SET deleted_at = NULL WHERE id = $1`, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.unread(t, e.b); got != 1 {
		t.Errorf("unread count after restore = %d, want 1", got)
	}
}
