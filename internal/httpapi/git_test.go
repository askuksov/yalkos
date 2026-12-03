package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
)

type fakeGit struct {
	res     gitlink.ReceiveResult
	err     error
	got     []byte
	conn    uuid.UUID
	hdr     http.Header
	unknown bool
	gate    chan struct{}
	entered chan struct{}
}

func (f *fakeGit) Accepting(context.Context, uuid.UUID) (bool, error) { return !f.unknown, nil }

func (f *fakeGit) Receive(_ context.Context, conn uuid.UUID, h http.Header, body []byte) (gitlink.ReceiveResult, error) {
	if f.gate != nil {
		f.entered <- struct{}{}
		<-f.gate
		return f.res, f.err
	}
	f.conn, f.hdr, f.got = conn, h, body
	return f.res, f.err
}

func gitRouter(g GitReceiver) http.Handler {
	return NewRouter(Deps{Git: g, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))})
}

func TestGitHookStatus(t *testing.T) {
	id := uuid.New()
	cases := []struct {
		res    gitlink.ReceiveResult
		err    error
		status int
		body   string
	}{
		{gitlink.Accepted, nil, 202, `{"status":"accepted"}`},
		{gitlink.Duplicate, nil, 202, `{"status":"duplicate"}`},
		{gitlink.Ignored, nil, 202, `{"status":"ignored"}`},
		{gitlink.Rejected, nil, 401, `{"status":"rejected"}`},
		{gitlink.Unknown, nil, 404, `{"status":"not_found"}`},
		{0, errors.New("db down"), 500, `{"status":"error"}`},
	}
	for _, c := range cases {
		f := &fakeGit{res: c.res, err: c.err}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/git/"+id.String(), strings.NewReader(`{"a":1}`))
		req.Header.Set("X-Forgejo-Event-Type", "push")
		gitRouter(f).ServeHTTP(rec, req)
		if rec.Code != c.status || strings.TrimSpace(rec.Body.String()) != c.body {
			t.Errorf("result %v: %d %s, want %d %s", c.res, rec.Code, rec.Body.String(), c.status, c.body)
		}
		if f.conn != id || string(f.got) != `{"a":1}` || f.hdr.Get("X-Forgejo-Event-Type") != "push" {
			t.Errorf("receiver got conn %v body %q", f.conn, f.got)
		}
	}
}

func TestGitHookLimits(t *testing.T) {
	f := &fakeGit{res: gitlink.Accepted}
	h := gitRouter(f)
	id := uuid.New().String()

	rec := httptest.NewRecorder()
	big := httptest.NewRequest(http.MethodPost, "/api/git/"+id, strings.NewReader(strings.Repeat("x", 11<<20)))
	h.ServeHTTP(rec, big)
	if rec.Code != 413 || strings.TrimSpace(rec.Body.String()) != `{"status":"too_large"}` || f.got != nil {
		t.Fatalf("11 MiB: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	chunked := httptest.NewRequest(http.MethodPost, "/api/git/"+id, io.MultiReader(strings.NewReader(strings.Repeat("x", 11<<20))))
	chunked.ContentLength = -1
	h.ServeHTTP(rec, chunked)
	if rec.Code != 413 || f.got != nil {
		t.Fatalf("11 MiB without length: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/git/"+id, nil))
	if rec.Code != 405 || rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/not-a-uuid", strings.NewReader("{}")))
	if rec.Code != 404 || f.got != nil {
		t.Fatalf("bad id: %d", rec.Code)
	}
}

func TestGitHookAbsentWithoutService(t *testing.T) {
	rec := httptest.NewRecorder()
	gitRouter(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/"+uuid.New().String(), strings.NewReader("{}")))
	if rec.Code != 404 {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestGitHookLimitedIs429(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/git/"+uuid.New().String(), strings.NewReader("{}"))
	gitRouter(&fakeGit{res: gitlink.Limited}).ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || strings.TrimSpace(rec.Body.String()) != `{"status":"limited"}` {
		t.Fatalf("limited: %d %s", rec.Code, rec.Body.String())
	}
}

// countingReader reports how much of the body was read.
type countingReader struct{ n int }

func (c *countingReader) Read(p []byte) (int, error) {
	c.n += len(p)
	return len(p), nil
}

// The body of a request to an unknown or disabled connection is not read.
func TestGitHookUnknownConnectionSkipsTheBody(t *testing.T) {
	body := &countingReader{}
	req := httptest.NewRequest(http.MethodPost, "/api/git/"+uuid.New().String(), io.LimitReader(body, 5<<20))
	rec := httptest.NewRecorder()
	gitRouter(&fakeGit{unknown: true}).ServeHTTP(rec, req)
	if rec.Code != 404 || body.n != 0 {
		t.Fatalf("status %d, read %d bytes", rec.Code, body.n)
	}
}

// One connection holds only a few bodies at once (more get 503), and other
// connections are not blocked by it.
func TestGitHookCapsBodiesInFlightPerConnection(t *testing.T) {
	f := &fakeGit{res: gitlink.Accepted, gate: make(chan struct{}), entered: make(chan struct{}, 64)}
	h := gitRouter(f)
	busy := uuid.New().String()
	done := make(chan int, maxGitPerConnection+1)
	for range maxGitPerConnection {
		go func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/"+busy, strings.NewReader("{}")))
			done <- rec.Code
		}()
	}
	for range maxGitPerConnection {
		<-f.entered
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/"+busy, strings.NewReader("{}")))
	if rec.Code != http.StatusServiceUnavailable || strings.TrimSpace(rec.Body.String()) != `{"status":"busy"}` {
		t.Fatalf("over the connection's cap: %d %s", rec.Code, rec.Body.String())
	}
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/"+uuid.New().String(), strings.NewReader("{}")))
		done <- rec.Code
	}()
	<-f.entered // another connection gets in while the first one is full
	close(f.gate)
	for range maxGitPerConnection + 1 {
		if code := <-done; code != 202 {
			t.Fatalf("in flight: %d", code)
		}
	}
}

// A body that does not arrive in time is dropped with 408.
func TestGitHookBodyDeadline(t *testing.T) {
	old := gitBodyTimeout
	gitBodyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { gitBodyTimeout = old })
	srv := httptest.NewServer(gitRouter(&fakeGit{res: gitlink.Accepted}))
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "POST /api/git/%s HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"a\"", uuid.New()); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
