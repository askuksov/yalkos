package live_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/comment"
	"github.com/askuksov/yalkos/internal/domain/event"
	"github.com/askuksov/yalkos/internal/domain/event/eventtest"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testdb"
	"github.com/askuksov/yalkos/internal/testfx"
)

// listen opens a second connection that listens on the live channel.
func listen(t *testing.T, dbURL string) *pgx.Conn {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("listen connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	if _, err := conn.Exec(ctx, "LISTEN "+live.Channel); err != nil {
		t.Fatalf("LISTEN: %v", err)
	}
	return conn
}

// waitNote returns the next payload, or ok false when none arrives in d.
func waitNote(t *testing.T, conn *pgx.Conn, d time.Duration) (map[string]any, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	n, err := conn.WaitForNotification(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, false
		}
		t.Fatalf("WaitForNotification: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(n.Payload), &m); err != nil {
		t.Fatalf("payload %q: %v", n.Payload, err)
	}
	return m, true
}

func noNote(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	if m, ok := waitNote(t, conn, 200*time.Millisecond); ok {
		t.Fatalf("unexpected notification %v", m)
	}
}

func fixedNow() time.Time { return time.Date(2026, 12, 18, 10, 20, 30, 456_000_000, time.UTC) }

func TestLiveNotifyOnlyOnCommit(t *testing.T) {
	dbURL, pool := testdb.New(t)
	conn := listen(t, dbURL)
	ctx := context.Background()
	pub := live.NewPublisher(fixedNow)
	id := uuid.New()
	ev := live.Event{Kind: live.KindLabel, Action: "create", ID: id}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.Publish(ctx, q.New(tx), ev); err != nil {
		t.Fatal(err)
	}
	noNote(t, conn)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	m, ok := waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification after commit")
	}
	if m["kind"] != "label" || m["action"] != "create" || m["id"] != id.String() || m["at"] != "2026-12-18T10:20:30.456Z" {
		t.Errorf("payload = %v", m)
	}

	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.Publish(ctx, q.New(tx), ev); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	noNote(t, conn)
}

func TestLiveStartOverSendsOnce(t *testing.T) {
	dbURL, pool := testdb.New(t)
	conn := listen(t, dbURL)
	ctx := context.Background()
	pub := live.NewPublisher(fixedNow)
	runs := 0
	err := kit.InTx(ctx, pool, q.New(pool), func(db *q.Queries) error {
		runs++
		if err := pub.Publish(ctx, db, live.Event{Kind: live.KindLabel, Action: "update", ID: uuid.New()}); err != nil {
			return err
		}
		if runs == 1 {
			return kit.ErrStartOver
		}
		return nil
	})
	if err != nil || runs != 2 {
		t.Fatalf("InTx = %v after %d runs", err, runs)
	}
	if _, ok := waitNote(t, conn, 2*time.Second); !ok {
		t.Fatal("no notification")
	}
	noNote(t, conn)
}

func TestLiveEmitMapsChange(t *testing.T) {
	pool, users, clock := testfx.New(t)
	dbURL := pool.Config().ConnString()
	conn := listen(t, dbURL)
	ctx := context.Background()
	projects := project.New(pool, clock)
	issues := issue.New(pool, projects, clock)
	comments := comment.New(pool, issues, nil, clock)
	p, err := projects.Create(ctx, users.Admin, project.CreateInput{Key: "YLK", Name: "Yalkos"})
	if err != nil {
		t.Fatal(err)
	}
	is, err := issues.Create(ctx, users.Member, issue.CreateInput{ProjectID: &p.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := comments.Create(ctx, users.Member, is.ID, "hello", nil)
	if err != nil {
		t.Fatal(err)
	}

	n := live.NewPublisher(fixedNow)
	ctx = live.WithOrigin(ctx, live.Origin{Via: "mcp", Client: "t1"})
	change := event.Change{
		Resource: event.Comment, Action: event.Create, EntityID: c.ID,
		ProjectIDs: []uuid.UUID{p.ID}, ActorID: users.Member.ID,
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return n.Emit(ctx, tx, change) }); err != nil {
		t.Fatal(err)
	}
	m, ok := waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification")
	}
	want := map[string]any{
		"kind": "comment", "action": "create", "id": c.ID.String(), "projectIds": []any{p.ID.String()},
		"issueId": is.ID.String(), "actorId": users.Member.ID.String(), "via": "mcp", "client": "t1",
		"at": "2026-12-18T10:20:30.456Z",
	}
	if len(m) != len(want) {
		t.Errorf("payload = %v, want %v", m, want)
	}
	for k, v := range want {
		if got, _ := json.Marshal(m[k]); string(got) != mustJSON(t, v) {
			t.Errorf("%s = %s, want %s", k, got, mustJSON(t, v))
		}
	}

	// A comment that is gone has no issue to name.
	gone := event.Change{Resource: event.Comment, Action: event.Remove, EntityID: uuid.New(), ActorID: users.Member.ID}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return n.Emit(ctx, tx, gone) }); err != nil {
		t.Fatal(err)
	}
	m, ok = waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification for removed comment")
	}
	if _, has := m["issueId"]; has || m["action"] != "remove" {
		t.Errorf("removed comment payload = %v", m)
	}
}

// TestCommentEventsNameTheProject checks that every comment event names the
// project of its issue, a removed comment's too: the hub sends an event
// without projects to everyone.
func TestCommentEventsNameTheProject(t *testing.T) {
	pool, users, clock := testfx.New(t)
	conn := listen(t, pool.Config().ConnString())
	ctx := context.Background()
	projects := project.New(pool, clock)
	issues := issue.New(pool, projects, clock)
	comments := comment.New(pool, issues, nil, clock)
	comments.SetEmitter(live.NewPublisher(fixedNow))
	p, err := projects.Create(ctx, users.Admin, project.CreateInput{Key: "SEC", Name: "Secret", Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	is, err := issues.Create(ctx, users.Admin, issue.CreateInput{ProjectID: &p.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := comments.Create(ctx, users.Admin, is.ID, "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := comments.Update(ctx, users.Admin, c.ID, "hello again"); err != nil {
		t.Fatal(err)
	}
	if err := comments.Delete(ctx, users.Admin, c.ID); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"create", "update", "remove"} {
		m, ok := waitNote(t, conn, 2*time.Second)
		if !ok {
			t.Fatalf("no notification for %s", action)
		}
		if m["kind"] != "comment" || m["action"] != action || mustJSON(t, m["projectIds"]) != mustJSON(t, []string{p.ID.String()}) {
			t.Errorf("%s payload = %v", action, m)
		}
	}
}

// TestRoleChangePublishesAccess checks the role change wiring: the hub
// learns that what the user sees changed.
func TestRoleChangePublishesAccess(t *testing.T) {
	pool, users, _ := testfx.New(t)
	conn := listen(t, pool.Config().ConnString())
	ctx := context.Background()
	accounts := account.New(pool, time.Now, "http://yalkos.test")
	accounts.SetAccessNotifier(live.Access)
	if err := accounts.UpdateMemberRole(ctx, users.Owner, users.Admin.ID, account.RoleMember); err != nil {
		t.Fatal(err)
	}
	m, ok := waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification")
	}
	if m["kind"] != "access" {
		t.Errorf("payload = %v", m)
	}
	for _, k := range []string{"action", "id", "projectIds"} {
		if _, has := m[k]; has {
			t.Errorf("access event has %s: %v", k, m)
		}
	}
	noNote(t, conn)
}

// wantAccessNote checks that the next notification is an access event.
func wantAccessNote(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	m, ok := waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification")
	}
	if m["kind"] != "access" {
		t.Errorf("payload = %v, want an access event", m)
	}
}

// TestNewAdminPublishesAccess checks that the hub hears of an Owner or Admin
// who did not exist before: the Owner made at setup, an Admin who accepts an
// invite.
func TestNewAdminPublishesAccess(t *testing.T) {
	_, pool := testdb.New(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	conn := listen(t, pool.Config().ConnString())
	accounts := account.New(pool, time.Now, "http://yalkos.test")
	accounts.SetAccessNotifier(live.Access)
	if err := accounts.RefreshSetupCode(ctx); err != nil {
		t.Fatal(err)
	}
	owner, _, err := accounts.Setup(ctx, account.SetupInput{
		Code: accounts.SetupCode(), WorkspaceName: "Acme", Name: "Owner",
		Email: "owner@example.com", Password: "owner-password",
	}, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	wantAccessNote(t, conn)

	inv, err := accounts.CreateInvite(ctx, owner, account.RoleAdmin, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(inv.URL, "http://yalkos.test/invite/")
	if _, _, err := accounts.AcceptInvite(ctx, token, "Admin", "admin@example.com", "admin-password"); err != nil {
		t.Fatal(err)
	}
	wantAccessNote(t, conn)
	noNote(t, conn)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLiveDefaultOriginIsCLI(t *testing.T) {
	dbURL, pool := testdb.New(t)
	conn := listen(t, dbURL)
	ctx := context.Background()
	n := live.NewPublisher(fixedNow)
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return n.Emit(ctx, tx, event.Change{Resource: event.Label, Action: event.Update, EntityID: uuid.New()})
	})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification")
	}
	if _, has := m["client"]; has || m["via"] != "cli" || m["kind"] != "label" {
		t.Errorf("payload = %v", m)
	}
	if _, has := m["actorId"]; has {
		t.Errorf("payload has actorId: %v", m)
	}
}

func TestLiveReset(t *testing.T) {
	dbURL, pool := testdb.New(t)
	conn := listen(t, dbURL)
	ctx := context.Background()
	if err := kit.InTx(ctx, pool, q.New(pool), func(db *q.Queries) error { return live.Reset(ctx, db) }); err != nil {
		t.Fatal(err)
	}
	m, ok := waitNote(t, conn, 2*time.Second)
	if !ok {
		t.Fatal("no notification")
	}
	if m["kind"] != "reset" || m["via"] != "cli" {
		t.Errorf("payload = %v", m)
	}
	for _, k := range []string{"action", "id"} {
		if _, has := m[k]; has {
			t.Errorf("reset has %s: %v", k, m)
		}
	}
}

func TestFanOutOrderAndError(t *testing.T) {
	_, pool := testdb.New(t)
	ctx := context.Background()
	a, b := eventtest.NewRecorder(t, pool), eventtest.NewRecorder(t, pool)
	boom := errors.New("boom")
	a.Fail = boom
	c := event.Change{Resource: event.Issue, Action: event.Create, EntityID: uuid.New()}

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return live.FanOut{a, b}.Emit(ctx, tx, c) })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if got := len(b.Events(t)); got != 0 {
		t.Errorf("%d changes recorded after the first emitter failed", got)
	}

	a.Fail = nil
	var order []string
	a.Probe = func(context.Context, pgx.Tx, event.Change) error { order = append(order, "a"); return nil }
	b.Probe = func(context.Context, pgx.Tx, event.Change) error { order = append(order, "b"); return nil }
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return live.FanOut{a, b}.Emit(ctx, tx, c) }); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Errorf("order = %v", order)
	}
	// Both recorders write to the same table.
	if got := len(a.Events(t)); got != 2 {
		t.Errorf("recorded %d changes, want one per emitter", got)
	}
}
