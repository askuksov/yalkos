package live

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// ringSize is how many of the latest events the hub keeps for resuming.
	ringSize = 1000
	// maxStreams is how many subscriptions one user may have open.
	maxStreams = 10
	// subBuffer is how many events wait for a subscriber before it counts as
	// too slow; the last place is kept for the reset that ends it.
	subBuffer = 256
	// minBackoff and maxBackoff bound the wait before listening again.
	minBackoff = time.Second
	maxBackoff = 30 * time.Second
	// nameTimeout bounds the lookup of an actor's name.
	nameTimeout = 5 * time.Second
)

// Errors of Subscribe.
var (
	ErrTooManyStreams = errors.New("live: too many open streams")
	ErrClosed         = errors.New("live: hub is closed")
)

// Envelope is a numbered event as subscribers receive it.
type Envelope struct {
	// Seq numbers the events of one hub from 1. A lost connection takes a
	// number of its own when listening starts again, which the reset sent
	// then carries; other resets carry the latest number instead of a new one.
	Seq       uint64
	Event     Event
	ActorName string
	// Data is the JSON sent to browsers: the event plus "actorName" when the
	// name is known. It is shared between subscribers and must not be changed.
	Data []byte
}

// Sub is one subscription to the hub.
type Sub struct {
	// C delivers events in order. It is closed when the subscription ends: by
	// Close, by Hub.Close, or after a reset when the subscriber fell behind.
	// The subscription counts against the user's streams until Close, even
	// after C is closed: the stream that holds it is still open until then.
	C <-chan Envelope
	// Replay are the events after the resume point, oldest first, to be sent
	// before those from C.
	Replay []Envelope
	// Reset tells that the resume point is unknown or too old: the subscriber
	// must reload everything.
	Reset bool
	// Seq is the latest number taken when the subscription opened: the events
	// from C come after it.
	Seq uint64

	hub      *Hub
	user     uuid.UUID
	c        chan Envelope
	done     bool // C is closed; guarded by hub.mu
	released bool // no longer counted; guarded by hub.mu
}

// Close ends the subscription and gives its place back; it is safe to call
// more than once.
func (s *Sub) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.drop(s)
	if s.released {
		return
	}
	s.released = true
	s.hub.streams[s.user]--
	if s.hub.streams[s.user] <= 0 {
		delete(s.hub.streams, s.user)
	}
}

// Hub listens for the events committed to the database, numbers them, keeps
// the latest for resuming and hands them to subscribers.
type Hub struct {
	connect func(ctx context.Context) (*pgx.Conn, error)
	names   NameSource
	log     *slog.Logger
	epoch   string
	done    chan struct{}

	// Test hooks, set before Run.
	onListen  func()
	onDeliver func(seq uint64)

	mu     sync.Mutex
	closed bool
	seq    uint64
	// floor is the lowest resume point the ring can continue from. While
	// nobody listens it is above seq, so no point can be resumed from.
	floor   uint64
	ring    *ring
	subs    map[*Sub]struct{}
	streams map[uuid.UUID]int
}

// NewHub creates a hub that listens over connections from connect and names
// actors through names. Call Run to start it.
func NewHub(connect func(ctx context.Context) (*pgx.Conn, error), names NameSource, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return &Hub{
		connect: connect, names: names, log: logger, epoch: hex.EncodeToString(b),
		done: make(chan struct{}), ring: newRing(ringSize),
		subs: map[*Sub]struct{}{}, streams: map[uuid.UUID]int{},
	}
}

// Epoch identifies this hub's numbering: sequence numbers of another epoch
// mean nothing to it.
func (h *Hub) Epoch() string { return h.epoch }

// Run listens until ctx is done or the hub is closed. When the connection is
// lost the events kept so far can no longer be resumed from; it connects
// again after 1 s, doubling the wait up to 30 s while it fails. Every time it
// starts listening it sends subscribers a reset, since changes made while
// nobody listened are lost.
func (h *Hub) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-h.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	backoff := minBackoff
	for {
		listened, err := h.listen(ctx)
		if ctx.Err() != nil {
			return
		}
		if listened {
			h.gap()
			backoff = minBackoff
		}
		h.log.Warn("live: listening stopped", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// listen connects, listens and handles notifications until it fails; listened
// tells whether it got as far as listening.
func (h *Hub) listen(ctx context.Context) (listened bool, err error) {
	conn, err := h.connect(ctx)
	if err != nil {
		return false, fmt.Errorf("connect: %w", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return false, fmt.Errorf("listen: %w", err)
	}
	h.mu.Lock()
	if h.seq < h.floor {
		// Take the number gap set aside: the reset below carries it, and it
		// is the first point resuming works from again.
		h.seq = h.floor
	}
	h.mu.Unlock()
	h.resetAll()
	if h.onListen != nil {
		h.onListen()
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return true, fmt.Errorf("wait: %w", err)
		}
		h.handle(ctx, n.Payload)
	}
}

// handle numbers the event in payload, keeps it and hands it out.
func (h *Hub) handle(ctx context.Context, payload string) {
	var e Event
	if err := json.Unmarshal([]byte(payload), &e); err != nil {
		// Something changed that clients cannot be told about precisely.
		h.log.Error("live: unreadable event", "err", err)
		e = Event{Kind: KindReset, At: time.Now()}
	}
	name := h.actorName(ctx, e)
	data, err := encode(e, name)
	if err != nil {
		h.log.Error("live: encode event", "err", err)
		e, name = Event{Kind: KindReset, At: time.Now()}, ""
		data, _ = encode(e, "") // a reset always encodes
	}
	h.mu.Lock()
	h.seq++
	env := Envelope{Seq: h.seq, Event: e, ActorName: name, Data: data}
	if old, evicted := h.ring.push(env); evicted {
		h.floor = old.Seq
	}
	for s := range h.subs {
		h.send(s, env)
	}
	seq := h.seq
	h.mu.Unlock()
	if h.onDeliver != nil {
		h.onDeliver(seq)
	}
}

// actorName returns the name of e's actor, or "" when there is none or it
// cannot be read: the event goes out either way.
func (h *Hub) actorName(ctx context.Context, e Event) string {
	if e.ActorID == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, nameTimeout)
	defer cancel()
	names, err := h.names.Names(ctx, []uuid.UUID{*e.ActorID})
	if err != nil {
		h.log.Warn("live: actor name", "actor", *e.ActorID, "err", err)
		return ""
	}
	return names[*e.ActorID]
}

// encode writes e as JSON with "actorName" added when name is not empty.
func encode(e Event, name string) ([]byte, error) {
	b, err := json.Marshal(e)
	if err != nil || name == "" {
		return b, err
	}
	n, err := json.Marshal(name)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(b)+len(n)+len(`,"actorName":`))
	out = append(out, b[:len(b)-1]...)
	out = append(out, `,"actorName":`...)
	out = append(out, n...)
	return append(out, '}'), nil
}

// Subscribe opens a subscription for user. after is "" for a fresh start or
// "<epoch>:<seq>" of the last event the subscriber has; events after it are
// put in Replay, or Reset is set when they are no longer known.
func (h *Hub) Subscribe(user uuid.UUID, after string) (*Sub, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if h.streams[user] >= maxStreams {
		return nil, ErrTooManyStreams
	}
	c := make(chan Envelope, subBuffer)
	s := &Sub{C: c, Seq: h.seq, hub: h, user: user, c: c}
	if after != "" {
		if seq, ok := h.resumable(after); ok {
			for _, env := range h.ring.last(int(h.seq - seq)) {
				if env.Event.forUser(user) {
					s.Replay = append(s.Replay, env)
				}
			}
		} else {
			s.Reset = true
		}
	}
	h.subs[s] = struct{}{}
	h.streams[user]++
	return s, nil
}

// resumable parses after and tells whether the ring has every event after it.
// h.mu must be held.
func (h *Hub) resumable(after string) (uint64, bool) {
	epoch, n, ok := strings.Cut(after, ":")
	if !ok || epoch != h.epoch {
		return 0, false
	}
	seq, err := strconv.ParseUint(n, 10, 64)
	if err != nil || seq < h.floor || seq > h.seq {
		return 0, false
	}
	return seq, true
}

// Close ends every subscription; Subscribe fails with ErrClosed from then on
// and Run returns.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	close(h.done)
	for s := range h.subs {
		h.drop(s)
	}
}

// send hands env to s without ever blocking. A subscriber whose buffer has
// only the last place left gets a reset there instead and is dropped.
// h.mu must be held.
func (h *Hub) send(s *Sub, env Envelope) {
	if !env.Event.forUser(s.user) {
		return
	}
	if len(s.c) < cap(s.c)-1 {
		s.c <- env
		return
	}
	select {
	case s.c <- h.resetEnvelope():
	default:
	}
	h.drop(s)
}

// resetAll sends every subscriber a reset. h.mu must not be held.
func (h *Hub) resetAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	env := h.resetEnvelope()
	for s := range h.subs {
		h.send(s, env)
	}
}

// gap forgets the kept events, since some after them were missed, and sets
// aside the next number for the reset sent when listening starts again.
// Until then no point can be resumed from, including those handed out while
// nobody listens: changes committed meanwhile are lost. From then on resuming
// from the reset's number works, resuming from any point before it needs a
// reset.
func (h *Hub) gap() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ring.clear()
	h.floor = h.seq + 1
}

// resetEnvelope returns a reset numbered with the latest number taken.
// h.mu must be held.
func (h *Hub) resetEnvelope() Envelope {
	e := Event{Kind: KindReset, At: time.Now()}
	data, _ := encode(e, "") // an Event always encodes
	return Envelope{Seq: h.seq, Event: e, Data: data}
}

// drop stops delivering to s once; its place is given back by Close.
// h.mu must be held.
func (h *Hub) drop(s *Sub) {
	if s.done {
		return
	}
	s.done = true
	delete(h.subs, s)
	close(s.c)
}

// ring keeps the latest events, oldest first.
type ring struct {
	buf  []Envelope
	head int // index of the oldest
	n    int
}

func newRing(size int) *ring { return &ring{buf: make([]Envelope, size)} }

// push adds e and returns the event it pushed out, if any.
func (r *ring) push(e Envelope) (old Envelope, evicted bool) {
	if r.n < len(r.buf) {
		r.buf[(r.head+r.n)%len(r.buf)] = e
		r.n++
		return Envelope{}, false
	}
	old = r.buf[r.head]
	r.buf[r.head] = e
	r.head = (r.head + 1) % len(r.buf)
	return old, true
}

// last returns a copy of the newest k events, oldest first.
func (r *ring) last(k int) []Envelope {
	if k <= 0 {
		return nil
	}
	out := make([]Envelope, k)
	for i := range k {
		out[i] = r.buf[(r.head+r.n-k+i)%len(r.buf)]
	}
	return out
}

func (r *ring) clear() {
	clear(r.buf)
	r.head, r.n = 0, 0
}
