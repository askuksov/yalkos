package live_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

const (
	sessionToken = "session-token"
	apiKey       = "yal_api_key"
)

// sessions authenticates sessionToken as user and apiKey as the same user.
// After revokeAfter session lookups (0 = never) the session is gone; after
// hangAfter lookups (0 = never) a lookup waits until it is canceled; after
// gateAfter lookups (0 = never) the user has to set up two-factor authentication.
type sessions struct {
	user        account.User
	revokeAfter int64
	hangAfter   int64
	gateAfter   int64
	calls       atomic.Int64
}

func (s *sessions) UserByAPIKey(_ context.Context, key string) (account.User, error) {
	if key == apiKey {
		return s.user, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

func (s *sessions) UserBySession(ctx context.Context, token string) (account.User, error) {
	n := s.calls.Add(1)
	if s.hangAfter > 0 && n > s.hangAfter {
		<-ctx.Done()
		return account.User{}, fmt.Errorf("find session: %w", ctx.Err())
	}
	if token != sessionToken || (s.revokeAfter > 0 && n > s.revokeAfter) {
		return account.User{}, account.ErrUnauthenticated
	}
	u := s.user
	u.TwoFactorGated = s.gateAfter > 0 && n > s.gateAfter
	return u, nil
}

// eventsApp is a running hub behind the events handler.
type eventsApp struct {
	hub  *running
	pool *pgxpool.Pool
	srv  *httptest.Server
}

// opts sets up the events handler and its server.
type opts struct {
	heartbeat time.Duration
	// writeTimeout and checkTimeout default to wait.
	writeTimeout, checkTimeout time.Duration
	// config, when set, changes the server before it starts.
	config func(*http.Server)
	// tight gives the server's connections a small send buffer, so that a
	// client that does not read soon blocks the handler's writes.
	tight bool
}

// tinyBuffer is the socket buffer size asked for by tight connections; the
// system raises it to its minimum.
const tinyBuffer = 1024

// newEventsApp serves the events handler behind authentication.
func newEventsApp(t *testing.T, s *sessions, o opts) eventsApp {
	t.Helper()
	if o.writeTimeout == 0 {
		o.writeTimeout = wait
	}
	if o.checkTimeout == 0 {
		o.checkTimeout = wait
	}
	pool, users, _ := testfx.New(t)
	s.user = users.Member
	h := start(t, live.NewHub(connector(pool.Config().ConnString()), live.NewNames(q.New(pool)), quiet, live.NewAccess(q.New(pool))))
	base, _ := url.Parse("http://yalkos.test")
	auth := authn.Middleware(s, base, quiet)
	srv := httptest.NewUnstartedServer(auth(live.HandlerWith(h.Hub, s, o.heartbeat, o.writeTimeout, o.checkTimeout, quiet)))
	if o.tight {
		srv.Config.ConnState = func(c net.Conn, st http.ConnState) {
			if tc, ok := c.(*net.TCPConn); ok && st == http.StateNew {
				_ = tc.SetWriteBuffer(tinyBuffer)
			}
		}
	}
	if o.config != nil {
		o.config(srv.Config)
	}
	srv.Start()
	// Streams end with the hub; the server closes after that.
	t.Cleanup(srv.Close)
	t.Cleanup(h.Close)
	return eventsApp{hub: h, pool: pool, srv: srv}
}

// frame is one message of an event stream.
type frame struct {
	id, event, data, comment string
	hasID                    bool
}

// stream is an open event stream read straight from the connection, so that
// every read has a deadline.
type stream struct {
	conn net.Conn
	resp *http.Response
	br   *bufio.Reader
}

// open requests target with the session cookie and header, and returns the
// stream after its headers.
func (a eventsApp) open(t *testing.T, target string, header http.Header) *stream {
	t.Helper()
	return a.dial(t, &net.Dialer{}, target, header)
}

// openTight is open over a connection with a small receive buffer.
func (a eventsApp) openTight(t *testing.T, target string) *stream {
	t.Helper()
	d := &net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if cerr := c.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, tinyBuffer)
		}); cerr != nil {
			return cerr
		}
		return err
	}}
	return a.dial(t, d, target, nil)
}

func (a eventsApp) dial(t *testing.T, d *net.Dialer, target string, header http.Header) *stream {
	t.Helper()
	conn, err := d.Dial("tcp", a.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	req, _ := http.NewRequest(http.MethodGet, "http://"+a.srv.Listener.Addr().String()+target, nil)
	req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: sessionToken})
	for k, v := range header {
		req.Header[k] = v
	}
	_ = conn.SetDeadline(time.Now().Add(wait))
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatal(err)
	}
	return &stream{conn: conn, resp: resp, br: bufio.NewReader(resp.Body)}
}

// read returns the next frame, or the error that ended the stream.
func (s *stream) read() (frame, error) {
	_ = s.conn.SetDeadline(time.Now().Add(wait))
	var f frame
	lines := 0
	for {
		line, err := s.br.ReadString('\n')
		if err != nil {
			return f, err
		}
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			if lines == 0 {
				continue
			}
			return f, nil
		}
		lines++
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "":
			f.comment = value
		case "id":
			f.id, f.hasID = value, true
		case "event":
			f.event = value
		case "data":
			f.data = value
		}
	}
}

func (s *stream) next(t *testing.T) frame {
	t.Helper()
	f, err := s.read()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return f
}

// hello reads the first frame and checks that it is the hello of epoch at seq.
func (s *stream) hello(t *testing.T, epoch string, seq uint64) frame {
	t.Helper()
	f := s.next(t)
	var got struct {
		Epoch string `json:"epoch"`
		Seq   uint64 `json:"seq"`
	}
	if f.event != "hello" || json.Unmarshal([]byte(f.data), &got) != nil || got.Epoch != epoch || got.Seq != seq {
		t.Fatalf("hello = %+v, want epoch %s seq %d", f, epoch, seq)
	}
	return f
}

// wantEvent checks that f is the event e numbered seq.
func wantEvent(t *testing.T, f frame, epoch string, seq uint64, e live.Event) {
	t.Helper()
	var got live.Event
	if f.event != "" || f.id != fmt.Sprintf("%s:%d", epoch, seq) || json.Unmarshal([]byte(f.data), &got) != nil ||
		got.ID != e.ID || got.Kind != e.Kind {
		t.Fatalf("frame = %+v, want event %s at %s:%d", f, e.ID, epoch, seq)
	}
}

// wantJSONError checks a refused request: status, JSON content and an error.
func wantJSONError(t *testing.T, resp *http.Response, status int) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var body map[string]string
	err := json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != status || resp.Header.Get("Content-Type") != "application/json" || err != nil || body["error"] == "" {
		t.Fatalf("response = %d %v %v (%v), want %d with a JSON error", resp.StatusCode, resp.Header, body, err, status)
	}
}

func TestEventsHeadersAndHello(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	s := a.open(t, "/api/events", nil)
	if s.resp.StatusCode != http.StatusOK || !s.resp.Close {
		t.Fatalf("status = %d, close %v; want 200 on a connection closed after the stream", s.resp.StatusCode, s.resp.Close)
	}
	for k, want := range map[string]string{
		"Content-Type": "text/event-stream", "Cache-Control": "no-cache", "X-Accel-Buffering": "no",
	} {
		if got := s.resp.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	epoch := a.hub.Epoch()
	// A fresh stream starts from the current number, which it carries as its
	// id: a reconnect resumes from there.
	if f := s.hello(t, epoch, 0); f.id != epoch+":0" {
		t.Errorf("hello id = %q, want %s:0", f.id, epoch)
	}

	publish(t, a.pool, label(), label())
	a.hub.waitSeq(t, 2)
	if f := a.open(t, "/api/events", nil).hello(t, epoch, 2); f.id != epoch+":2" {
		t.Errorf("hello id after two events = %q, want %s:2", f.id, epoch)
	}
}

func TestEventsDeliversWithID(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	s := a.open(t, "/api/events", nil)
	epoch := a.hub.Epoch()
	s.hello(t, epoch, 0)
	e1, e2 := label(), label()
	publish(t, a.pool, e1)
	publish(t, a.pool, e2)
	wantEvent(t, s.next(t), epoch, 1, e1)
	wantEvent(t, s.next(t), epoch, 2, e2)
}

func TestEventsReplayFromQuery(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	es := []live.Event{label(), label(), label()}
	for _, e := range es {
		publish(t, a.pool, e)
	}
	a.hub.waitSeq(t, 3)
	epoch := a.hub.Epoch()

	s := a.open(t, "/api/events?after="+epoch+":1", nil)
	// Replayed events carry the ids: the hello must not move past them.
	if f := s.hello(t, epoch, 3); f.hasID {
		t.Errorf("hello before a replay has id %q", f.id)
	}
	wantEvent(t, s.next(t), epoch, 2, es[1])
	wantEvent(t, s.next(t), epoch, 3, es[2])
	e4 := label()
	publish(t, a.pool, e4)
	wantEvent(t, s.next(t), epoch, 4, e4)

	// Last-Event-ID, which EventSource sends on reconnect, wins over the query.
	s = a.open(t, "/api/events?after="+epoch+":1", http.Header{"Last-Event-Id": {epoch + ":3"}})
	s.hello(t, epoch, 4)
	wantEvent(t, s.next(t), epoch, 4, e4)
}

func TestEventsResetOnUnknownEpoch(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	publish(t, a.pool, label())
	a.hub.waitSeq(t, 1)
	epoch := a.hub.Epoch()
	s := a.open(t, "/api/events?after=0123456789abcdef:1", nil)
	// The reset carries the id, not the hello.
	if f := s.hello(t, epoch, 1); f.hasID {
		t.Errorf("hello before a reset has id %q", f.id)
	}
	f := s.next(t)
	if f.event != "reset" || f.data != "{}" || f.id != epoch+":1" {
		t.Fatalf("frame = %+v, want reset with id %s:1", f, epoch)
	}
	// The stream goes on after the reset.
	e := label()
	publish(t, a.pool, e)
	wantEvent(t, s.next(t), epoch, 2, e)
}

func TestEventsRejectsAPIKey(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := a.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	wantJSONError(t, resp, http.StatusUnauthorized)

	resp, err = a.srv.Client().Get(a.srv.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	wantJSONError(t, resp, http.StatusUnauthorized)
}

func TestEventsCap(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	epoch := a.hub.Epoch()
	var open []*stream
	for range 10 {
		s := a.open(t, "/api/events", nil)
		s.hello(t, epoch, 0)
		open = append(open, s)
	}
	s := a.open(t, "/api/events", nil)
	wantJSONError(t, s.resp, http.StatusTooManyRequests)

	// A stream the browser drops frees its place.
	_ = open[0].conn.Close()
	deadline := time.Now().Add(wait)
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		s := a.open(t, "/api/events", nil)
		if s.resp.StatusCode == http.StatusOK {
			s.hello(t, epoch, 0)
			break
		}
		_ = s.resp.Body.Close()
		if time.Now().After(deadline) {
			t.Fatalf("place not freed: %d", s.resp.StatusCode)
		}
		<-poll.C
	}
}

func TestEventsHeartbeat(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: 50 * time.Millisecond})
	s := a.open(t, "/api/events", nil)
	s.hello(t, a.hub.Epoch(), 0)
	if f := s.next(t); f.comment != "ping" || f.hasID || f.event != "" || f.data != "" {
		t.Fatalf("frame = %+v, want a ping", f)
	}
}

// The server's read timeout must not end a stream that is still wanted.
func TestEventsOutlivesReadTimeout(t *testing.T) {
	const readTimeout = 100 * time.Millisecond
	a := newEventsApp(t, &sessions{}, opts{heartbeat: 50 * time.Millisecond, config: func(s *http.Server) { s.ReadTimeout = readTimeout }})
	s := a.open(t, "/api/events", nil)
	s.hello(t, a.hub.Epoch(), 0)
	began := time.Now()
	for time.Since(began) < 3*readTimeout {
		if f := s.next(t); f.comment != "ping" {
			t.Fatalf("frame = %+v, want a ping", f)
		}
	}
}

func TestEventsEndsWhenSessionRevoked(t *testing.T) {
	// The first lookup authenticates the request, the second is the
	// heartbeat's check.
	a := newEventsApp(t, &sessions{revokeAfter: 1}, opts{heartbeat: 50 * time.Millisecond})
	s := a.open(t, "/api/events", nil)
	s.hello(t, a.hub.Epoch(), 0)
	f, err := s.read()
	if !errors.Is(err, io.EOF) {
		t.Fatalf("after revoking: frame %+v, err %v; want the stream to end", f, err)
	}
}

func TestLiveEndsWhenGated(t *testing.T) {
	// The first lookup authenticates the request, the second is the
	// heartbeat's check.
	a := newEventsApp(t, &sessions{gateAfter: 1}, opts{heartbeat: 50 * time.Millisecond})
	s := a.open(t, "/api/events", nil)
	s.hello(t, a.hub.Epoch(), 0)
	if f, err := s.read(); !errors.Is(err, io.EOF) {
		t.Fatalf("after gating: frame %+v, err %v; want the stream to end", f, err)
	}
}

func TestEventsEndWhenHubCloses(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute})
	s := a.open(t, "/api/events", nil)
	s.hello(t, a.hub.Epoch(), 0)
	a.hub.Close()
	if f, err := s.read(); !errors.Is(err, io.EOF) {
		t.Fatalf("after hub close: frame %+v, err %v; want the stream to end", f, err)
	}
}

func TestEventsEndsWhenSessionCheckHangs(t *testing.T) {
	a := newEventsApp(t, &sessions{hangAfter: 1}, opts{heartbeat: 50 * time.Millisecond, checkTimeout: 50 * time.Millisecond})
	s := a.open(t, "/api/events", nil)
	s.hello(t, a.hub.Epoch(), 0)
	if f, err := s.read(); !errors.Is(err, io.EOF) {
		t.Fatalf("after a hanging check: frame %+v, err %v; want the stream to end", f, err)
	}
}

// labels returns n label events.
func labels(n int) []live.Event {
	es := make([]live.Event, n)
	for i := range es {
		es[i] = label()
	}
	return es
}

// A client that stops reading loses its streams once a write times out, and
// their places are given back.
func TestEventsDropsClientThatStopsReading(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute, writeTimeout: 200 * time.Millisecond, tight: true})
	epoch := a.hub.Epoch()
	for range 10 {
		a.openTight(t, "/api/events").hello(t, epoch, 0)
	}
	// Far more than the socket buffers and the hub's buffer hold.
	publish(t, a.pool, labels(1000)...)
	a.hub.waitSeq(t, 1000)

	deadline := time.Now().Add(wait)
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		s := a.open(t, "/api/events", nil)
		if s.resp.StatusCode == http.StatusOK {
			s.hello(t, epoch, 1000)
			return
		}
		_ = s.resp.Body.Close()
		if time.Now().After(deadline) {
			t.Fatalf("streams of a client that stopped reading still held: %d", s.resp.StatusCode)
		}
		<-poll.C
	}
}

// A stream that falls behind gets the hub's reset, numbered, and then ends.
func TestEventsSlowStreamGetsResetAndEnds(t *testing.T) {
	a := newEventsApp(t, &sessions{}, opts{heartbeat: time.Minute, writeTimeout: time.Minute, tight: true})
	epoch := a.hub.Epoch()
	s := a.openTight(t, "/api/events")
	s.hello(t, epoch, 0)
	// The client reads nothing until the hub has handed everything out.
	publish(t, a.pool, labels(1000)...)
	a.hub.waitSeq(t, 1000)

	var last uint64
	for {
		f := s.next(t)
		if f.event == "reset" {
			if f.data != "{}" || f.id != fmt.Sprintf("%s:%d", epoch, last+1) {
				t.Fatalf("reset = %+v, want id %s:%d", f, epoch, last+1)
			}
			break
		}
		if f.id != fmt.Sprintf("%s:%d", epoch, last+1) {
			t.Fatalf("frame = %+v after seq %d", f, last)
		}
		last++
	}
	if last >= 1000 {
		t.Fatalf("all %d events came before the reset", last)
	}
	if f, err := s.read(); !errors.Is(err, io.EOF) {
		t.Fatalf("after the reset: frame %+v, err %v; want the stream to end", f, err)
	}
}
