package notification_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/notification"
)

// dueClock is a clock the test moves by hand.
type dueClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *dueClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *dueClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// dueEnv is an env with a service that checks due dates by a clock set by hand.
type dueEnv struct {
	env
	clk *dueClock
	due *notification.Service
}

func newDueEnv(t *testing.T, now time.Time) dueEnv {
	t.Helper()
	e := newEnv(t, notification.Options{})
	clk := &dueClock{t: now}
	return dueEnv{env: e, clk: clk, due: notification.New(e.pool, notification.Options{Now: clk.now})}
}

func (e dueEnv) check(t *testing.T) {
	t.Helper()
	if err := e.due.CheckDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// dueNotes are the due date notifications of an issue.
func dueNotes(t *testing.T, e env, issueID uuid.UUID) []note {
	t.Helper()
	var out []note
	for _, n := range notes(t, e.pool, issueID) {
		if n.Kind == notification.KindDueSoon || n.Kind == notification.KindOverdue {
			out = append(out, n)
		}
	}
	return out
}

func date(s string) *time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return &d
}

// createDue creates an issue by a, assigned to b and followed by c, due on day.
func (e dueEnv) createDue(ctx context.Context, t *testing.T, day string) issue.Issue {
	t.Helper()
	is := e.create(ctx, t, e.a, issue.CreateInput{AssigneeID: &e.b.ID, DueDate: date(day)})
	e.follow(t, is.ID, true, e.c)
	return is
}

func TestDueSoonOnce(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	is := e.createDue(ctx, t, "2026-03-11")

	e.check(t)
	got := dueNotes(t, e.env, is.ID)
	// The creator follows the issue as well.
	if k := kinds(got); len(got) != 3 || len(k[e.a.ID]) != 1 || len(k[e.b.ID]) != 1 || len(k[e.c.ID]) != 1 {
		t.Fatalf("due notifications = %+v, want one each for a, b and c", got)
	}
	for _, n := range got {
		if n.Kind != notification.KindDueSoon || n.Actor != uuid.Nil || n.Via != "" || n.Data["due"] != "2026-03-11" {
			t.Errorf("notification = %+v, want due_soon without actor and via, due 2026-03-11", n)
		}
		if !n.CreatedAt.Equal(e.clk.now()) {
			t.Errorf("created at %s, want %s", n.CreatedAt, e.clk.now())
		}
	}

	e.check(t)
	if again := dueNotes(t, e.env, is.ID); len(again) != 3 {
		t.Errorf("second check left %d due notifications, want 3", len(again))
	}
	if n := count(t, e.pool, "issue_due_notices"); n != 1 {
		t.Errorf("%d due notices, want 1", n)
	}
}

func TestOverdueOnce(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	overdue := e.createDue(ctx, t, "2026-03-09")
	today := e.createDue(ctx, t, "2026-03-10")
	later := e.createDue(ctx, t, "2026-03-12")

	for range 2 {
		e.check(t)
	}
	got := dueNotes(t, e.env, overdue.ID)
	if len(got) != 3 {
		t.Fatalf("overdue notifications = %+v, want one each for a, b and c", got)
	}
	for _, n := range got {
		if n.Kind != notification.KindOverdue || n.Data["due"] != "2026-03-09" {
			t.Errorf("notification = %+v, want overdue, due 2026-03-09", n)
		}
	}
	// Due today is neither: the reminder came the day before.
	if got := dueNotes(t, e.env, today.ID); len(got) != 0 {
		t.Errorf("due today: %+v, want none", got)
	}
	if got := dueNotes(t, e.env, later.ID); len(got) != 0 {
		t.Errorf("due in two days: %+v, want none", got)
	}
}

func TestDueSoonThenOverdue(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	is := e.createDue(ctx, t, "2026-03-11")
	e.check(t)
	e.clk.set(time.Date(2026, 3, 12, 0, 5, 0, 0, time.UTC))
	e.check(t)
	e.check(t)

	byKind := map[notification.Kind]int{}
	for _, n := range dueNotes(t, e.env, is.ID) {
		byKind[n.Kind]++
	}
	if byKind[notification.KindDueSoon] != 3 || byKind[notification.KindOverdue] != 3 {
		t.Errorf("notifications by kind = %v, want 3 due_soon and 3 overdue", byKind)
	}
}

func TestDueSkipsCompletedAndDeleted(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	done := e.createDue(ctx, t, "2026-03-11")
	canceled := e.createDue(ctx, t, "2026-03-09")
	deleted := e.createDue(ctx, t, "2026-03-11")
	open := e.createDue(ctx, t, "2026-03-11")
	for id, state := range map[uuid.UUID]string{done.ID: "Done", canceled.ID: "Canceled"} {
		st := e.state(t, e.p.ID, state)
		if _, err := e.issues.Update(ctx, e.a, id, issue.Patch{StateID: &st.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.issues.Delete(ctx, e.a, deleted.ID); err != nil {
		t.Fatal(err)
	}

	e.check(t)
	for name, id := range map[string]uuid.UUID{"completed": done.ID, "canceled": canceled.ID, "deleted": deleted.ID} {
		if got := dueNotes(t, e.env, id); len(got) != 0 {
			t.Errorf("%s issue: %+v, want none", name, got)
		}
	}
	if got := dueNotes(t, e.env, open.ID); len(got) != 3 {
		t.Errorf("open issue: %+v, want 3", got)
	}
	if n := count(t, e.pool, "issue_due_notices"); n != 1 {
		t.Errorf("%d due notices, want 1", n)
	}
}

func TestDueDateChangeNotifiesAgain(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	is := e.createDue(ctx, t, "2026-03-11")
	e.check(t)

	e.clk.set(time.Date(2026, 3, 11, 9, 0, 0, 0, time.UTC))
	if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{DueDate: kit.Opt[time.Time]{Set: true, Value: date("2026-03-12")}}); err != nil {
		t.Fatal(err)
	}
	e.check(t)
	e.check(t)

	days := map[string]int{}
	for _, n := range dueNotes(t, e.env, is.ID) {
		if n.Kind != notification.KindDueSoon {
			t.Errorf("notification = %+v, want due_soon", n)
		}
		days[n.Data["due"]]++
	}
	if len(days) != 2 || days["2026-03-11"] != 3 || days["2026-03-12"] != 3 {
		t.Errorf("notifications by due date = %v, want 3 for each of 2026-03-11 and 2026-03-12", days)
	}
}

func TestDueUsesUTCDate(t *testing.T) {
	// 23:30 UTC on March 10 is already March 11 at UTC+3.
	zone := time.FixedZone("EEST", 3*3600)
	e := newDueEnv(t, time.Date(2026, 3, 10, 23, 30, 0, 0, time.UTC).In(zone))
	ctx := context.Background()
	tomorrow := e.createDue(ctx, t, "2026-03-11")
	dayAfter := e.createDue(ctx, t, "2026-03-12")
	today := e.createDue(ctx, t, "2026-03-10")

	e.check(t)
	if got := dueNotes(t, e.env, tomorrow.ID); len(got) != 3 || got[0].Kind != notification.KindDueSoon {
		t.Errorf("due on the 11th: %+v, want due_soon", got)
	}
	if got := dueNotes(t, e.env, dayAfter.ID); len(got) != 0 {
		t.Errorf("due on the 12th: %+v, want none", got)
	}
	if got := dueNotes(t, e.env, today.ID); len(got) != 0 {
		t.Errorf("due on the 10th: %+v, want none", got)
	}
}

func TestDueFollowsPrefsAndFollowing(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	is := e.createDue(ctx, t, "2026-03-11")
	e.follow(t, is.ID, false, e.a)
	e.follow(t, is.ID, true, e.d)
	e.pref(t, e.c, notification.CategoryDueDates, notification.TargetInbox, false)
	if _, err := e.pool.Exec(ctx, `UPDATE users SET disabled = true WHERE id = $1`, e.d.ID); err != nil {
		t.Fatal(err)
	}

	e.check(t)
	got := dueNotes(t, e.env, is.ID)
	if len(got) != 1 || got[0].User != e.b.ID {
		t.Errorf("due notifications = %+v, want only b's: a unfollowed, c turned the inbox off, d is disabled", got)
	}
	// The notice is recorded even when nobody is told.
	if n := count(t, e.pool, "issue_due_notices"); n != 1 {
		t.Errorf("%d due notices, want 1", n)
	}
}

func TestDueWithoutAssignee(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{DueDate: date("2026-03-11")})

	e.check(t)
	if got := dueNotes(t, e.env, is.ID); len(got) != 1 || got[0].User != e.a.ID {
		t.Errorf("due notifications = %+v, want the creator's only", got)
	}
}

func TestOverdueOnlyWithinAWeek(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	eight := e.createDue(ctx, t, "2026-03-02")
	seven := e.createDue(ctx, t, "2026-03-03")

	e.check(t)
	if got := dueNotes(t, e.env, eight.ID); len(got) != 0 {
		t.Errorf("due 8 days ago: %+v, want none", got)
	}
	if got := dueNotes(t, e.env, seven.ID); len(got) != 3 || got[0].Kind != notification.KindOverdue {
		t.Errorf("due 7 days ago: %+v, want overdue for a, b and c", got)
	}
}

func TestDueSkipsWhatChangedSinceListed(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	deleted := e.createDue(ctx, t, "2026-03-11")
	done := e.createDue(ctx, t, "2026-03-11")
	moved := e.createDue(ctx, t, "2026-03-11")
	kept := e.createDue(ctx, t, "2026-03-11")
	notification.SetAfterDueList(e.due, func() {
		if err := e.issues.Delete(ctx, e.a, deleted.ID); err != nil {
			t.Error(err)
		}
		st := e.state(t, e.p.ID, "Done")
		if _, err := e.issues.Update(ctx, e.a, done.ID, issue.Patch{StateID: &st.ID}); err != nil {
			t.Error(err)
		}
		if _, err := e.issues.Update(ctx, e.a, moved.ID, issue.Patch{DueDate: kit.Opt[time.Time]{Set: true, Value: date("2026-03-20")}}); err != nil {
			t.Error(err)
		}
	})

	e.check(t)
	for name, id := range map[string]uuid.UUID{"deleted": deleted.ID, "completed": done.ID, "moved": moved.ID} {
		if got := dueNotes(t, e.env, id); len(got) != 0 {
			t.Errorf("%s issue: %+v, want none", name, got)
		}
	}
	if got := dueNotes(t, e.env, kept.ID); len(got) != 3 {
		t.Errorf("untouched issue: %+v, want 3", got)
	}
	if n := count(t, e.pool, "issue_due_notices"); n != 1 {
		t.Errorf("%d due notices, want 1", n)
	}
}
