package live_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testdb"
	"github.com/askuksov/yalkos/internal/testfx"
)

// listenApp is the application_name of the hub's connection in these tests.
const listenApp = "yalkos-live-listen"

const wait = 5 * time.Second

// quiet keeps the hub's warnings out of the test output.
var quiet = slog.New(slog.DiscardHandler)

func connector(dbURL string) func(context.Context) (*pgx.Conn, error) {
	return func(ctx context.Context) (*pgx.Conn, error) {
		cfg, err := pgx.ParseConfig(dbURL)
		if err != nil {
			return nil, err
		}
		cfg.RuntimeParams["application_name"] = listenApp
		return pgx.ConnectConfig(ctx, cfg)
	}
}

// noDB is a connect func for tests that never run the hub.
func noDB(context.Context) (*pgx.Conn, error) { return nil, errors.New("no database") }

type fakeNames struct {
	m   map[uuid.UUID]string
	err error
}

func (f fakeNames) Names(context.Context, []uuid.UUID) (map[uuid.UUID]string, error) {
	return f.m, f.err
}

// running is a hub that runs until the test ends.
type running struct {
	*live.Hub
	ready     chan struct{}
	delivered atomic.Uint64
	signal    chan struct{}
}

// start runs h until the test ends and waits until it listens.
func start(t *testing.T, h *live.Hub) *running {
	t.Helper()
	r := &running{Hub: h, ready: make(chan struct{}, 8), signal: make(chan struct{}, 1)}
	live.OnListen(h, func() {
		select {
		case r.ready <- struct{}{}:
		default:
		}
	})
	live.OnDeliver(h, func(seq uint64) {
		r.delivered.Store(seq)
		select {
		case r.signal <- struct{}{}:
		default:
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		h.Close()
		<-done
	})
	r.waitReady(t)
	return r
}

func (r *running) waitReady(t *testing.T) {
	t.Helper()
	select {
	case <-r.ready:
	case <-time.After(wait):
		t.Fatal("hub does not listen")
	}
}

// waitSeq waits until the hub has handed out event seq.
func (r *running) waitSeq(t *testing.T, seq uint64) {
	t.Helper()
	timeout := time.After(wait)
	for r.delivered.Load() < seq {
		select {
		case <-r.signal:
		case <-timeout:
			t.Fatalf("hub handed out %d events, want %d", r.delivered.Load(), seq)
		}
	}
}

func publish(t *testing.T, pool *pgxpool.Pool, es ...live.Event) {
	t.Helper()
	ctx := context.Background()
	pub := live.NewPublisher(fixedNow)
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, e := range es {
			if err := pub.Publish(ctx, q.New(tx), e); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func label() live.Event { return live.Event{Kind: live.KindLabel, Action: "update", ID: uuid.New()} }

func subscribe(t *testing.T, h *live.Hub, user uuid.UUID, after string) *live.Sub {
	t.Helper()
	s, err := h.Subscribe(user, after)
	if err != nil {
		t.Fatalf("Subscribe(%q): %v", after, err)
	}
	t.Cleanup(s.Close)
	return s
}

func next(t *testing.T, s *live.Sub) live.Envelope {
	t.Helper()
	select {
	case e, ok := <-s.C:
		if !ok {
			t.Fatal("subscription closed")
		}
		return e
	case <-time.After(wait):
		t.Fatal("no event")
	}
	return live.Envelope{}
}

func seqs(es []live.Envelope) []uint64 {
	out := make([]uint64, len(es))
	for i, e := range es {
		out[i] = e.Seq
	}
	return out
}

func TestHubNumbersAndFansOut(t *testing.T) {
	pool, users, _ := testfx.New(t)
	h := start(t, live.NewHub(connector(pool.Config().ConnString()), live.NewNames(q.New(pool)), quiet, noPrivate{}))
	s1 := subscribe(t, h.Hub, users.Member.ID, "")
	s2 := subscribe(t, h.Hub, users.Admin.ID, "")
	if s1.Reset || len(s1.Replay) != 0 {
		t.Errorf("fresh subscription: reset %v, replay %v", s1.Reset, s1.Replay)
	}
	actor := users.Member.ID
	e1, e2 := label(), label()
	e1.ActorID, e2.ActorID = &actor, &actor
	publish(t, pool, e1)
	publish(t, pool, e2)

	for _, s := range []*live.Sub{s1, s2} {
		for i, want := range []live.Event{e1, e2} {
			got := next(t, s)
			if got.Seq != uint64(i+1) || got.Event.ID != want.ID || got.Event.Kind != live.KindLabel {
				t.Errorf("event %d = seq %d %+v, want seq %d id %s", i, got.Seq, got.Event, i+1, want.ID)
			}
			if got.Event.ActorID == nil || *got.Event.ActorID != actor || got.Event.Via != "cli" || !got.Event.At.Equal(fixedNow()) {
				t.Errorf("event %d = %+v", i, got.Event)
			}
			if got.ActorName != users.Member.Name {
				t.Errorf("actor name = %q, want %q", got.ActorName, users.Member.Name)
			}
			var m map[string]any
			if err := json.Unmarshal(got.Data, &m); err != nil {
				t.Fatalf("data %s: %v", got.Data, err)
			}
			if m["actorName"] != users.Member.Name || m["id"] != want.ID.String() || m["kind"] != "label" ||
				m["actorId"] != actor.String() || m["at"] != "2026-12-18T10:20:30.456Z" {
				t.Errorf("data = %s", got.Data)
			}
		}
	}
}

func TestHubNameFailureKeepsEvent(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{err: errors.New("boom")}, quiet, noPrivate{}))
	s := subscribe(t, h.Hub, uuid.New(), "")
	actor := uuid.New()
	e := label()
	e.ActorID = &actor
	publish(t, pool, e)
	got := next(t, s)
	if got.Seq != 1 || got.Event.ID != e.ID || got.ActorName != "" {
		t.Errorf("got seq %d %+v name %q", got.Seq, got.Event, got.ActorName)
	}
	var m map[string]any
	if err := json.Unmarshal(got.Data, &m); err != nil {
		t.Fatal(err)
	}
	if _, has := m["actorName"]; has || m["actorId"] != actor.String() {
		t.Errorf("data = %s", got.Data)
	}
}

func TestHubResume(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	publish(t, pool, label(), label(), label())
	h.waitSeq(t, 3)

	s := subscribe(t, h.Hub, uuid.New(), h.Epoch()+":1")
	if s.Reset || fmt.Sprint(seqs(s.Replay)) != "[2 3]" || s.Seq != 3 {
		t.Errorf("reset %v, replay %v, seq %d", s.Reset, seqs(s.Replay), s.Seq)
	}
	for _, e := range s.Replay {
		if e.Event.Kind != live.KindLabel || len(e.Data) == 0 {
			t.Errorf("replayed %+v", e)
		}
	}
	// Nothing is lost or repeated between the replay and the stream.
	publish(t, pool, label())
	if got := next(t, s); got.Seq != 4 {
		t.Errorf("next seq = %d, want 4", got.Seq)
	}

	s = subscribe(t, h.Hub, uuid.New(), h.Epoch()+":4")
	if s.Reset || len(s.Replay) != 0 || s.Seq != 4 {
		t.Errorf("up to date: reset %v, replay %v, seq %d", s.Reset, seqs(s.Replay), s.Seq)
	}
}

func inboxFor(user uuid.UUID) live.Event {
	return live.Event{Kind: live.KindInbox, Action: "create", UserID: &user}
}

func TestHubUserEventOnlyToTarget(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	a, b := uuid.New(), uuid.New()
	sa := subscribe(t, h.Hub, a, "")
	sb := subscribe(t, h.Hub, b, "")

	publish(t, pool, inboxFor(a))
	publish(t, pool, label())

	got := next(t, sa)
	if got.Seq != 1 || got.Event.Kind != live.KindInbox || got.Event.UserID == nil || *got.Event.UserID != a {
		t.Errorf("a got seq %d %+v", got.Seq, got.Event)
	}
	var m map[string]any
	if err := json.Unmarshal(got.Data, &m); err != nil {
		t.Fatal(err)
	}
	if m["kind"] != "inbox" || m["userId"] != a.String() {
		t.Errorf("data = %s", got.Data)
	}
	if got := next(t, sa); got.Seq != 2 || got.Event.Kind != live.KindLabel {
		t.Errorf("a next = seq %d %+v, want the broadcast", got.Seq, got.Event)
	}
	// b skips the number it was not told about and hears the broadcast.
	if got := next(t, sb); got.Seq != 2 || got.Event.Kind != live.KindLabel {
		t.Errorf("b got seq %d %+v, want only the broadcast", got.Seq, got.Event)
	}
}

func TestHubReplaySkipsOtherUsersEvents(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	a, b := uuid.New(), uuid.New()
	publish(t, pool, label(), inboxFor(a), inboxFor(b), label())
	h.waitSeq(t, 4)

	sb := subscribe(t, h.Hub, b, h.Epoch()+":1")
	if sb.Reset || fmt.Sprint(seqs(sb.Replay)) != "[3 4]" {
		t.Errorf("b: reset %v, replay %v, want [3 4]", sb.Reset, seqs(sb.Replay))
	}
	sa := subscribe(t, h.Hub, a, h.Epoch()+":1")
	if sa.Reset || fmt.Sprint(seqs(sa.Replay)) != "[2 4]" {
		t.Errorf("a: reset %v, replay %v, want [2 4]", sa.Reset, seqs(sa.Replay))
	}
}

func TestHubResumeUnknownEpoch(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	publish(t, pool, label())
	h.waitSeq(t, 1)

	if len(h.Epoch()) != 16 {
		t.Errorf("epoch = %q", h.Epoch())
	}
	for _, after := range []string{"other:1", "garbage", h.Epoch() + ":x", h.Epoch() + ":9"} {
		s := subscribe(t, h.Hub, uuid.New(), after)
		if !s.Reset || len(s.Replay) != 0 {
			t.Errorf("%q: reset %v, replay %v", after, s.Reset, seqs(s.Replay))
		}
	}
}

func TestHubResumeTooOld(t *testing.T) {
	dbURL, pool := testdb.New(t)
	hub := live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{})
	live.SetRingSize(hub, 2)
	h := start(t, hub)
	publish(t, pool, label(), label(), label(), label())
	h.waitSeq(t, 4)

	s := subscribe(t, h.Hub, uuid.New(), h.Epoch()+":1")
	if !s.Reset || len(s.Replay) != 0 {
		t.Errorf("too old: reset %v, replay %v", s.Reset, seqs(s.Replay))
	}
	s = subscribe(t, h.Hub, uuid.New(), h.Epoch()+":2")
	if s.Reset || fmt.Sprint(seqs(s.Replay)) != "[3 4]" {
		t.Errorf("oldest kept: reset %v, replay %v", s.Reset, seqs(s.Replay))
	}
}

func TestHubReconnectSendsReset(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	s := subscribe(t, h.Hub, uuid.New(), "")
	publish(t, pool, label())
	if got := next(t, s); got.Seq != 1 {
		t.Fatalf("seq = %d", got.Seq)
	}

	terminate(t, pool)
	got := next(t, s)
	if got.Event.Kind != live.KindReset || got.Seq != 2 {
		t.Fatalf("after losing the connection got seq %d %+v", got.Seq, got.Event)
	}
	var m map[string]any
	if err := json.Unmarshal(got.Data, &m); err != nil || m["kind"] != "reset" {
		t.Errorf("reset data = %s (%v)", got.Data, err)
	}
	h.waitReady(t)

	publish(t, pool, label())
	if got := next(t, s); got.Seq != 3 || got.Event.Kind != live.KindLabel {
		t.Errorf("after reconnect got seq %d %+v", got.Seq, got.Event)
	}
}

// terminate ends the hub's listening connection.
func terminate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(),
		`SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		  WHERE application_name = $1 AND datname = current_database()`, listenApp).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("terminated %d backends: %v", n, err)
	}
}

func TestHubResumeAfterReconnectReset(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	s := subscribe(t, h.Hub, uuid.New(), "")
	publish(t, pool, label())
	if got := next(t, s); got.Seq != 1 {
		t.Fatalf("seq = %d", got.Seq)
	}
	terminate(t, pool)
	reset := next(t, s)
	if reset.Event.Kind != live.KindReset || reset.Seq != 2 {
		t.Fatalf("got seq %d %+v, want a reset at 2", reset.Seq, reset.Event)
	}
	h.waitReady(t)

	// A client that reloaded on the reset resumes from it.
	r := subscribe(t, h.Hub, uuid.New(), h.Epoch()+":2")
	if r.Reset || len(r.Replay) != 0 {
		t.Errorf("resume from the reset: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
	// Events from before the gap cannot be replayed.
	if old := subscribe(t, h.Hub, uuid.New(), h.Epoch()+":1"); !old.Reset || len(old.Replay) != 0 {
		t.Errorf("resume from before the gap: reset %v, replay %v", old.Reset, seqs(old.Replay))
	}

	publish(t, pool, label())
	if got := next(t, r); got.Seq != 3 {
		t.Errorf("after the reset got seq %d", got.Seq)
	}
	h.waitSeq(t, 3)
	r = subscribe(t, h.Hub, uuid.New(), h.Epoch()+":2")
	if r.Reset || fmt.Sprint(seqs(r.Replay)) != "[3]" {
		t.Errorf("resume from the reset later: reset %v, replay %v", r.Reset, seqs(r.Replay))
	}
}

// TestHubOutageCursorNeedsReset checks that a cursor handed out while the hub
// does not listen is never resumed from: a change committed then is missed,
// so the client must reload.
func TestHubOutageCursorNeedsReset(t *testing.T) {
	dbURL, pool := testdb.New(t)
	var down atomic.Bool
	failed := make(chan struct{}, 8)
	connect := connector(dbURL)
	h := start(t, live.NewHub(func(ctx context.Context) (*pgx.Conn, error) {
		if down.Load() {
			select {
			case failed <- struct{}{}:
			default:
			}
			return nil, errors.New("database down")
		}
		return connect(ctx)
	}, fakeNames{}, quiet, noPrivate{}))
	s := subscribe(t, h.Hub, uuid.New(), "")
	publish(t, pool, label())
	if got := next(t, s); got.Seq != 1 {
		t.Fatalf("seq = %d", got.Seq)
	}

	down.Store(true)
	terminate(t, pool)
	select {
	case <-failed: // the hub has noticed the loss and tries again
	case <-time.After(wait):
		t.Fatal("hub does not connect again")
	}
	// Clients that open a stream during the outage get cursors that look
	// current: a fresh one and one resuming from before the outage.
	fresh, err := h.Subscribe(uuid.New(), "")
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := h.Subscribe(uuid.New(), h.Epoch()+":1")
	if err != nil {
		t.Fatal(err)
	}
	cursors := []uint64{fresh.Seq, resumed.Seq}
	publish(t, pool, label()) // nobody listens: this change is lost
	fresh.Close()
	resumed.Close()

	down.Store(false)
	h.waitReady(t)
	for _, c := range cursors {
		after := fmt.Sprintf("%s:%d", h.Epoch(), c)
		if r := subscribe(t, h.Hub, uuid.New(), after); !r.Reset || len(r.Replay) != 0 {
			t.Errorf("resume from %s issued during the outage: reset %v, replay %v",
				after, r.Reset, seqs(r.Replay))
		}
	}
}

func TestHubSlowSubscriber(t *testing.T) {
	dbURL, pool := testdb.New(t)
	h := start(t, live.NewHub(connector(dbURL), fakeNames{}, quiet, noPrivate{}))
	user := uuid.New()
	slow := subscribe(t, h.Hub, user, "")
	es := make([]live.Event, 300)
	for i := range es {
		es[i] = label()
	}
	publish(t, pool, es...)
	h.waitSeq(t, 300)

	var got []live.Envelope
	for e := range slow.C {
		got = append(got, e)
	}
	if len(got) != 256 {
		t.Fatalf("slow subscriber got %d envelopes, want 256", len(got))
	}
	for i, e := range got[:255] {
		if e.Seq != uint64(i+1) || e.Event.Kind != live.KindLabel {
			t.Fatalf("envelope %d = seq %d %s", i, e.Seq, e.Event.Kind)
		}
	}
	if last := got[255]; last.Event.Kind != live.KindReset || last.Seq != 256 {
		t.Errorf("last envelope = seq %d %s, want a reset at 256", last.Seq, last.Event.Kind)
	}
	// The dropped subscription counts against the user's streams until its
	// stream closes it.
	for range 9 {
		subscribe(t, h.Hub, user, "")
	}
	if _, err := h.Subscribe(user, ""); !errors.Is(err, live.ErrTooManyStreams) {
		t.Fatalf("11th stream with a dropped one open: err = %v", err)
	}
	slow.Close()
	subscribe(t, h.Hub, user, "")
}

func TestHubStreamCap(t *testing.T) {
	h := live.NewHub(noDB, fakeNames{}, quiet, noPrivate{})
	t.Cleanup(h.Close)
	user := uuid.New()
	var first *live.Sub
	for i := range 10 {
		s := subscribe(t, h, user, "")
		if i == 0 {
			first = s
		}
	}
	if _, err := h.Subscribe(user, ""); !errors.Is(err, live.ErrTooManyStreams) {
		t.Fatalf("11th stream: err = %v", err)
	}
	subscribe(t, h, uuid.New(), "")
	first.Close()
	first.Close()
	subscribe(t, h, user, "")
}

func TestHubCloseEndsSubs(t *testing.T) {
	h := live.NewHub(noDB, fakeNames{}, quiet, noPrivate{})
	var subs []*live.Sub
	for range 3 {
		subs = append(subs, subscribe(t, h, uuid.New(), ""))
	}
	h.Close()
	for i, s := range subs {
		select {
		case _, ok := <-s.C:
			if ok {
				t.Errorf("sub %d got an event", i)
			}
		case <-time.After(wait):
			t.Errorf("sub %d not closed", i)
		}
	}
	if _, err := h.Subscribe(uuid.New(), ""); !errors.Is(err, live.ErrClosed) {
		t.Errorf("Subscribe after Close: err = %v", err)
	}
	h.Close()
}
