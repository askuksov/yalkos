package notification_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/comment"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/event/eventtest"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

// env is a workspace whose issue, comment and project changes go through the
// notification emitter. a is the usual actor; b, c and d are teammates.
type env struct {
	pool       *pgxpool.Pool
	users      testfx.Users
	a, b, c, d account.User
	projects   *project.Service
	issues     *issue.Service
	comments   *comment.Service
	svc        *notification.Service
	p          project.Project
}

func newEnv(t *testing.T, o notification.Options, after ...event.Emitter) env {
	t.Helper()
	pool, users, clock := testfx.New(t)
	o.Now = clock
	e := env{
		pool: pool, users: users,
		a: users.Member, b: users.Admin, c: users.Owner, d: testfx.AddUser(t, pool, users.Owner, account.RoleMember),
		projects: project.New(pool, clock),
		svc:      notification.New(pool, o),
	}
	e.issues = issue.New(pool, e.projects, clock)
	e.comments = comment.New(pool, e.issues, nil, clock)
	emit := append(live.FanOut{e.svc}, after...)
	e.projects.SetEmitter(emit)
	e.issues.SetEmitter(emit)
	e.comments.SetEmitter(emit)
	p, err := e.projects.Create(context.Background(), users.Admin, project.CreateInput{Key: "YLK", Name: "Yalkos"})
	if err != nil {
		t.Fatal(err)
	}
	e.p = p
	return e
}

func (e env) create(ctx context.Context, t *testing.T, actor account.User, in issue.CreateInput) issue.Issue {
	t.Helper()
	in.ProjectID = &e.p.ID
	if in.Title == "" {
		in.Title = "t"
	}
	is, err := e.issues.Create(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	return is
}

func (e env) state(t *testing.T, projectID uuid.UUID, name string) project.State {
	t.Helper()
	states, err := e.projects.States(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range states {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no state %q", name)
	return project.State{}
}

// follow subscribes users to an issue by hand; subscribed false is an unfollow.
func (e env) follow(t *testing.T, issueID uuid.UUID, subscribed bool, users ...account.User) {
	t.Helper()
	for _, u := range users {
		if _, err := e.pool.Exec(context.Background(), `INSERT INTO issue_subscriptions
			(issue_id, user_id, reason, subscribed, created_at, updated_at) VALUES ($1, $2, 'manual', $3, now(), now())
			ON CONFLICT (issue_id, user_id) DO UPDATE SET subscribed = EXCLUDED.subscribed`, issueID, u.ID, subscribed); err != nil {
			t.Fatal(err)
		}
	}
}

func (e env) pref(t *testing.T, u account.User, c notification.Category, target notification.Target, enabled bool) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO notification_prefs (user_id, category, target, enabled)
		VALUES ($1, $2, $3, $4)`, u.ID, string(c), string(target), enabled); err != nil {
		t.Fatal(err)
	}
}

func (e env) channel(t *testing.T, u account.User) notification.Target {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO notification_channels (user_id, kind, name, config, created_at, updated_at)
		VALUES ($1, 'ntfy', 'phone', '{}', now(), now()) RETURNING id`, u.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return notification.Target(id.String())
}

func mention(u account.User) string { return "[@" + u.Name + "](mention:" + u.ID.String() + ")" }

type note struct {
	User, Actor uuid.UUID
	Kind        notification.Kind
	CommentID   *uuid.UUID
	Via         string
	Data        map[string]string
	CreatedAt   time.Time
	Dispatched  *time.Time
}

func notes(t *testing.T, pool *pgxpool.Pool, issueID uuid.UUID) []note {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT user_id, actor_id, kind, comment_id, coalesce(via, ''), data,
		created_at, dispatched_at FROM notifications WHERE issue_id = $1 ORDER BY created_at, user_id`, issueID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (note, error) {
		var n note
		var actor *uuid.UUID
		err := r.Scan(&n.User, &actor, &n.Kind, &n.CommentID, &n.Via, &n.Data, &n.CreatedAt, &n.Dispatched)
		if actor != nil {
			n.Actor = *actor
		}
		return n, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// kinds lists the kinds each user got, in order.
func kinds(ns []note) map[uuid.UUID][]notification.Kind {
	out := map[uuid.UUID][]notification.Kind{}
	for _, n := range ns {
		out[n.User] = append(out[n.User], n.Kind)
	}
	return out
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNotifyAssigneeOnCreate(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})

	got := notes(t, e.pool, is.ID)
	if len(got) != 1 || got[0].User != e.b.ID || got[0].Kind != notification.KindAssigned || got[0].Actor != e.a.ID {
		t.Fatalf("notifications = %+v, want one assigned to b by a", got)
	}
	want := sorted([]sub{{e.a.ID, "creator", true}, {e.b.ID, "assignee", true}})
	if subs := sorted(subscriptions(t, e.pool, is.ID)); !slices.Equal(subs, want) {
		t.Errorf("subscriptions = %+v, want %+v", subs, want)
	}
}

func TestNotifyReassign(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &e.c.ID}}); err != nil {
		t.Fatal(err)
	}

	got := kinds(notes(t, e.pool, is.ID))
	if !slices.Equal(got[e.c.ID], []notification.Kind{notification.KindAssigned}) {
		t.Errorf("c got %v, want [assigned]", got[e.c.ID])
	}
	if !slices.Equal(got[e.b.ID], []notification.Kind{notification.KindAssigned, notification.KindUnassigned}) {
		t.Errorf("b got %v, want [assigned unassigned]", got[e.b.ID])
	}
	if !slices.Contains(subscriptions(t, e.pool, is.ID), sub{e.c.ID, "assignee", true}) {
		t.Errorf("c not subscribed as assignee: %+v", subscriptions(t, e.pool, is.ID))
	}
}

func TestNotifyStateToFollowers(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.follow(t, is.ID, true, e.b, e.c)
	progress := e.state(t, e.p.ID, "In Progress")
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{StateID: &progress.ID}); err != nil {
		t.Fatal(err)
	}

	got := notes(t, e.pool, is.ID)
	if len(got) != 2 {
		t.Fatalf("notifications = %+v, want two", got)
	}
	for _, n := range got {
		if n.User != e.b.ID && n.User != e.c.ID {
			t.Errorf("notified %v, want only b and c", n.User)
		}
		if n.Kind != notification.KindState || n.Data["from"] != "Todo" || n.Data["to"] != "In Progress" || n.Actor != e.a.ID {
			t.Errorf("notification = %+v, want state Todo → In Progress by a", n)
		}
	}
}

func TestNotifyNoStateOnMove(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	other, err := e.projects.Create(ctx, e.users.Admin, project.CreateInput{Key: "OTH", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.follow(t, is.ID, true, e.b)
	moved, err := e.issues.Move(ctx, e.a, is.ID, other.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.StateID == is.StateID {
		t.Fatal("the move kept the state: the test proves nothing")
	}
	if got := notes(t, e.pool, is.ID); len(got) != 0 {
		t.Errorf("notifications = %+v, want none", got)
	}
}

func TestNotifyNoStateOnStateDeletion(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	review, err := e.projects.CreateState(ctx, e.c, e.p.ID, project.StateInput{Name: "Review", Type: project.Started, Color: "#ff0000"})
	if err != nil {
		t.Fatal(err)
	}
	is := e.create(ctx, t, e.a, issue.CreateInput{StateID: &review.ID})
	e.follow(t, is.ID, true, e.b)
	progress := e.state(t, e.p.ID, "In Progress")
	if err := e.projects.DeleteState(ctx, e.c, review.ID, &progress.ID); err != nil {
		t.Fatal(err)
	}
	if got := notes(t, e.pool, is.ID); len(got) != 0 {
		t.Errorf("notifications = %+v, want none", got)
	}
}

func TestNotifyCommentAndMention(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	// b created the issue, so b follows it.
	is := e.create(ctx, t, e.b, issue.CreateInput{})
	cm, err := e.comments.Create(ctx, e.a, is.ID, "Looks good, "+mention(e.c)+" can **you** check?", nil)
	if err != nil {
		t.Fatal(err)
	}

	got := notes(t, e.pool, is.ID)
	if len(got) != 2 {
		t.Fatalf("notifications = %+v, want two", got)
	}
	for _, n := range got {
		if n.CommentID == nil || *n.CommentID != cm.ID || n.Actor != e.a.ID {
			t.Errorf("notification = %+v, want comment %v by a", n, cm.ID)
		}
		switch n.User {
		case e.b.ID:
			if n.Kind != notification.KindComment || n.Data["excerpt"] != "Looks good, @"+e.c.Name+" can you check?" {
				t.Errorf("b got %+v, want a comment with its excerpt", n)
			}
		case e.c.ID:
			if n.Kind != notification.KindMentioned {
				t.Errorf("c got %s, want mentioned", n.Kind)
			}
		default:
			t.Errorf("notified %v", n.User)
		}
	}
	want := sorted([]sub{{e.b.ID, "creator", true}, {e.a.ID, "comment", true}, {e.c.ID, "mention", true}})
	if subs := sorted(subscriptions(t, e.pool, is.ID)); !slices.Equal(subs, want) {
		t.Errorf("subscriptions = %+v, want %+v", subs, want)
	}
}

func TestNotifyCommentEditOnlyNewMentions(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	cm, err := e.comments.Create(ctx, e.a, is.ID, "ping "+mention(e.c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.comments.Update(ctx, e.a, cm.ID, "ping "+mention(e.c)+" and "+mention(e.d)); err != nil {
		t.Fatal(err)
	}

	got := kinds(notes(t, e.pool, is.ID))
	if !slices.Equal(got[e.c.ID], []notification.Kind{notification.KindMentioned}) {
		t.Errorf("c got %v, want one mention (from the new comment)", got[e.c.ID])
	}
	if !slices.Equal(got[e.d.ID], []notification.Kind{notification.KindMentioned}) {
		t.Errorf("d got %v, want one mention (from the edit)", got[e.d.ID])
	}
	if len(got) != 2 {
		t.Errorf("notified %v, want only c and d", got)
	}
}

func TestNotifyUnfollowedGetsDirectOnly(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.follow(t, is.ID, false, e.b)
	if _, err := e.comments.Create(ctx, e.a, is.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	progress := e.state(t, e.p.ID, "In Progress")
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{StateID: &progress.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &e.b.ID}}); err != nil {
		t.Fatal(err)
	}

	if got := kinds(notes(t, e.pool, is.ID)); !slices.Equal(got[e.b.ID], []notification.Kind{notification.KindAssigned}) || len(got) != 1 {
		t.Errorf("notifications = %v, want only b assigned", got)
	}
	if !slices.Contains(subscriptions(t, e.pool, is.ID), sub{e.b.ID, "manual", false}) {
		t.Errorf("b's unfollow was overridden: %+v", subscriptions(t, e.pool, is.ID))
	}
}

func TestNotifyDisabledUserSkipped(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	gone := testfx.DisabledUser(t, e.pool, e.users.Owner)
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.follow(t, is.ID, true, e.b, gone)
	if _, err := e.comments.Create(ctx, e.a, is.ID, "see "+mention(gone), nil); err != nil {
		t.Fatal(err)
	}

	if got := kinds(notes(t, e.pool, is.ID)); !slices.Equal(got[e.b.ID], []notification.Kind{notification.KindComment}) || len(got) != 1 {
		t.Errorf("notifications = %v, want only b's comment", got)
	}
}

func TestNotifyOwnActionViaAPIKey(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := live.WithOrigin(context.Background(), live.Origin{Via: "mcp"})
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.a.ID, Description: "note to " + mention(e.a)})
	if _, err := e.comments.Create(ctx, e.a, is.ID, "again "+mention(e.a), nil); err != nil {
		t.Fatal(err)
	}
	if got := notes(t, e.pool, is.ID); len(got) != 0 {
		t.Errorf("notifications = %+v, want none for one's own actions", got)
	}
}

func TestNotifyMutedCategoryDoesNotSwallowAssignment(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	e.pref(t, e.b, notification.CategoryMentions, notification.TargetInbox, false)
	e.pref(t, e.b, notification.CategoryMentions, notification.TargetEmail, false)
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID, Description: "for " + mention(e.b)})

	if got := kinds(notes(t, e.pool, is.ID)); !slices.Equal(got[e.b.ID], []notification.Kind{notification.KindAssigned}) || len(got) != 1 {
		t.Errorf("notifications = %v, want one assigned for b", got)
	}
}

func TestNotifyMentionBeatsAssignment(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID, Description: "for " + mention(e.b)})

	if got := kinds(notes(t, e.pool, is.ID)); !slices.Equal(got[e.b.ID], []notification.Kind{notification.KindMentioned}) || len(got) != 1 {
		t.Errorf("notifications = %v, want one mention for b", got)
	}
}

func TestNotifyViaRecorded(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := live.WithOrigin(context.Background(), live.Origin{Via: "mcp"})
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})

	if got := notes(t, e.pool, is.ID); len(got) != 1 || got[0].Via != "mcp" {
		t.Errorf("notifications = %+v, want one via mcp", got)
	}
}

func TestNotifyRollbackLeavesNothing(t *testing.T) {
	// A recorder that fails never touches its table.
	rec := &eventtest.Recorder{Fail: errors.New("later emitter failed")}
	e := newEnv(t, notification.Options{}, rec)
	ctx := context.Background()
	if _, err := e.issues.Create(ctx, e.a, issue.CreateInput{ProjectID: &e.p.ID, Title: "t", AssigneeID: &e.b.ID}); !errors.Is(err, rec.Fail) {
		t.Fatalf("Create = %v, want the later emitter's error", err)
	}
	if n := count(t, e.pool, "notifications"); n != 0 {
		t.Errorf("%d notifications left", n)
	}
	if n := count(t, e.pool, "issue_subscriptions"); n != 0 {
		t.Errorf("%d subscriptions left", n)
	}
}

func TestNotifyStartOverOnce(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	// Created without notifications; the change is then emitted by hand.
	plain := issue.New(e.pool, e.projects, time.Now)
	is, err := plain.Create(ctx, e.a, issue.CreateInput{ProjectID: &e.p.ID, Title: "t", AssigneeID: &e.b.ID})
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	err = kit.InTxWith(ctx, e.pool, q.New(e.pool), func(tx pgx.Tx, _ *q.Queries) error {
		runs++
		if err := e.svc.Emit(ctx, tx, event.Change{
			Resource: event.Issue, Action: event.Create, EntityID: is.ID, ProjectIDs: []uuid.UUID{e.p.ID},
			ActorID: e.a.ID, At: time.Now(),
		}); err != nil {
			return err
		}
		if runs == 1 {
			return kit.ErrStartOver
		}
		return nil
	})
	if err != nil || runs != 2 {
		t.Fatalf("InTxWith = %v after %d runs", err, runs)
	}
	if got := notes(t, e.pool, is.ID); len(got) != 1 || got[0].User != e.b.ID {
		t.Errorf("notifications = %+v, want one for b", got)
	}
	if subs := subscriptions(t, e.pool, is.ID); len(subs) != 2 {
		t.Errorf("subscriptions = %+v, want a and b once each", subs)
	}
}

// batch records the users a batch was scheduled for.
type batch struct {
	mu    sync.Mutex
	users []uuid.UUID
}

func (b *batch) Schedule(_ context.Context, _ pgx.Tx, userID uuid.UUID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.users = append(b.users, userID)
	return nil
}

func TestNotifyDispatchByEmail(t *testing.T) {
	b := &batch{}
	e := newEnv(t, notification.Options{EmailEnabled: func() bool { return true }, Batch: b})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})
	e.follow(t, is.ID, true, e.c)
	progress := e.state(t, e.p.ID, "In Progress")
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{StateID: &progress.ID}); err != nil {
		t.Fatal(err)
	}

	for _, n := range notes(t, e.pool, is.ID) {
		switch n.Kind {
		case notification.KindAssigned:
			if n.Dispatched != nil {
				t.Errorf("assignment by email marked dispatched: %+v", n)
			}
		case notification.KindState:
			// States go to the inbox only by default.
			if n.Dispatched == nil || !n.Dispatched.Equal(n.CreatedAt) {
				t.Errorf("state change not marked dispatched at its creation: %+v", n)
			}
		}
	}
	// b by email; c's state change goes nowhere else but the inbox.
	if !slices.Equal(b.users, []uuid.UUID{e.b.ID}) {
		t.Errorf("batches scheduled for %v, want b only", b.users)
	}
}

// Batches are scheduled in user id order whatever order the comment names
// people in: two transactions scheduling the same users in opposite orders
// would deadlock on the batch jobs' rows.
func TestNotifyBatchesInUserOrder(t *testing.T) {
	b := &batch{}
	e := newEnv(t, notification.Options{Batch: b})
	ctx := context.Background()
	people := []account.User{e.b, e.c, e.d}
	for _, u := range people {
		e.channel(t, u)
	}
	byID := func(x, y account.User) int { return bytes.Compare(x.ID[:], y.ID[:]) }
	slices.SortFunc(people, byID)
	slices.Reverse(people)
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	text := "ping"
	for _, u := range people {
		text += " " + mention(u)
	}
	if _, err := e.comments.Create(ctx, e.a, is.ID, text, nil); err != nil {
		t.Fatal(err)
	}

	if len(b.users) != len(people) {
		t.Fatalf("batches scheduled for %v, want %d", b.users, len(people))
	}
	if !slices.IsSortedFunc(b.users, func(x, y uuid.UUID) int { return bytes.Compare(x[:], y[:]) }) {
		t.Errorf("batches scheduled for %v, want ascending user ids", b.users)
	}
}

func TestNotifyDispatchByChannel(t *testing.T) {
	b := &batch{}
	e := newEnv(t, notification.Options{Batch: b})
	ctx := context.Background()
	e.channel(t, e.c)
	muted := e.channel(t, e.d)
	e.pref(t, e.d, notification.CategoryAssignments, muted, false)
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})
	for _, u := range []account.User{e.c, e.d} {
		if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{AssigneeID: kit.Opt[uuid.UUID]{Set: true, Value: &u.ID}}); err != nil {
			t.Fatal(err)
		}
	}

	dispatched := map[uuid.UUID]bool{}
	for _, n := range notes(t, e.pool, is.ID) {
		if n.Kind == notification.KindAssigned {
			dispatched[n.User] = n.Dispatched != nil
		}
	}
	// Email is off: b has nowhere else to get it, d switched it off for the
	// only channel, c's channel takes it (and later c's unassignment).
	want := map[uuid.UUID]bool{e.b.ID: true, e.c.ID: false, e.d.ID: true}
	for u, d := range want {
		if dispatched[u] != d {
			t.Errorf("assignment of %v dispatched = %v, want %v", u, dispatched[u], d)
		}
	}
	if !slices.Equal(b.users, []uuid.UUID{e.c.ID, e.c.ID}) {
		t.Errorf("batches scheduled for %v, want c twice", b.users)
	}
}

func TestNotifyEveryTargetOffNoRow(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.follow(t, is.ID, true, e.b, e.c)
	e.pref(t, e.b, notification.CategoryComments, notification.TargetInbox, false)
	if _, err := e.comments.Create(ctx, e.a, is.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if got := kinds(notes(t, e.pool, is.ID)); len(got) != 1 || len(got[e.c.ID]) != 1 {
		t.Errorf("notifications = %v, want only c's comment", got)
	}
}

// published records the events it is asked to publish.
type published struct {
	mu     sync.Mutex
	events []live.Event
}

func (p *published) Publish(_ context.Context, _ *q.Queries, e live.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, e)
	return nil
}

func (p *published) inbox() []live.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events)
}

func TestNotifyPublishesInboxEvent(t *testing.T) {
	e := newEnv(t, notification.Options{})
	pub := &published{}
	e.svc.SetLive(pub)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})

	got := pub.inbox()
	if len(got) != 1 || got[0].Kind != live.KindInbox || got[0].UserID == nil || *got[0].UserID != e.b.ID {
		t.Fatalf("events = %+v, want one inbox event for b", got)
	}
	if got[0].IssueID == nil || *got[0].IssueID != is.ID {
		t.Errorf("issue id = %v, want %s", got[0].IssueID, is.ID)
	}

	// A change that notifies nobody publishes nothing.
	e.create(ctx, t, e.a, issue.CreateInput{})
	if n := len(pub.inbox()); n != 1 {
		t.Errorf("%d events after a change for nobody, want 1", n)
	}
}

func TestNotifyInboxEventPerRecipient(t *testing.T) {
	e := newEnv(t, notification.Options{})
	pub := &published{}
	e.svc.SetLive(pub)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID})
	e.follow(t, is.ID, true, e.c, e.d)
	st := e.state(t, e.p.ID, "In Progress")
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{StateID: &st.ID}); err != nil {
		t.Fatal(err)
	}

	var users []uuid.UUID
	for _, ev := range pub.inbox()[1:] {
		users = append(users, *ev.UserID)
	}
	slices.SortFunc(users, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	want := []uuid.UUID{e.b.ID, e.c.ID, e.d.ID}
	slices.SortFunc(want, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	if !slices.Equal(users, want) {
		t.Errorf("recipients = %v, want %v", users, want)
	}
}

func TestNotifyInboxEventNotAfterRollback(t *testing.T) {
	// The event goes out through pg_notify in the change's transaction, so a
	// rolled back change delivers nothing.
	e := newEnv(t, notification.Options{}, &eventtest.Recorder{Fail: errors.New("later emitter failed")})
	conn, err := pgx.Connect(context.Background(), e.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(context.Background(), "LISTEN "+live.Channel); err != nil {
		t.Fatal(err)
	}
	e.svc.SetLive(live.NewPublisher(time.Now))
	ctx := context.Background()
	if _, err := e.issues.Create(ctx, e.a, issue.CreateInput{ProjectID: &e.p.ID, Title: "t", AssigneeID: &e.b.ID}); err == nil {
		t.Fatal("Create succeeded, want the later emitter's error")
	}
	wctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	for {
		n, err := conn.WaitForNotification(wctx)
		if err != nil {
			return
		}
		var ev live.Event
		if json.Unmarshal([]byte(n.Payload), &ev) == nil && ev.Kind == live.KindInbox {
			t.Fatalf("inbox event delivered after rollback: %s", n.Payload)
		}
	}
}
