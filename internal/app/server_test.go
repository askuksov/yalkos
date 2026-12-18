package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
)

func TestNewServerTimeouts(t *testing.T) {
	srv := newServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 10s", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", srv.ReadTimeout)
	}
	if srv.IdleTimeout != 120*time.Second {
		t.Errorf("IdleTimeout = %v, want 120s", srv.IdleTimeout)
	}
}

// fakeQueue records how the queue was stopped.
type fakeQueue struct {
	softErr, hardErr error
	soft, hard       int
}

func (q *fakeQueue) Stop(ctx context.Context) error {
	q.soft++
	if q.softErr != nil {
		<-ctx.Done()
		return q.softErr
	}
	return nil
}

func (q *fakeQueue) StopAndCancel(context.Context) error { q.hard++; return q.hardErr }

func TestStopQueue(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	// Positive control: a soft stop that finishes in time is the only stop.
	q := &fakeQueue{}
	stopQueue(q, "delivery", time.Second, time.Second, logger)
	if q.soft != 1 || q.hard != 0 {
		t.Errorf("soft stop in time: soft=%d hard=%d, want 1 and 0", q.soft, q.hard)
	}

	// A soft stop that outlasts its window is followed by a hard stop.
	q = &fakeQueue{softErr: context.DeadlineExceeded}
	began := time.Now()
	stopQueue(q, "delivery", 50*time.Millisecond, time.Second, logger)
	if q.soft != 1 || q.hard != 1 {
		t.Errorf("soft stop timed out: soft=%d hard=%d, want 1 and 1", q.soft, q.hard)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("stopQueue took %v", d)
	}
}

// The log lines of a slow stop name the queue they are about.
func TestStopQueueNamesQueue(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	q := &fakeQueue{softErr: context.DeadlineExceeded, hardErr: errors.New("stuck")}
	stopQueue(q, "email", 10*time.Millisecond, time.Second, logger)
	out := logs.String()
	if strings.Count(out, "queue=email") != 2 || strings.Contains(out, "delivery") {
		t.Fatalf("logs do not name the email queue on both lines:\n%s", out)
	}
}

// An open event stream does not hold up shutdown: it ends, and Run returns
// well before the shutdown timeout.
func TestShutdownEndsEventStreams(t *testing.T) {
	url, pool := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	accounts := account.New(pool, time.Now, "http://localhost:8080")
	if err := accounts.RefreshSetupCode(ctx); err != nil {
		t.Fatal(err)
	}
	_, token, err := accounts.Setup(ctx, account.SetupInput{Code: accounts.SetupCode(), WorkspaceName: "W", Name: "O",
		Email: "o@example.com", Password: "owner-password"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	cfg := config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
	go func() { errCh <- Run(ctx, cfg, fstest.MapFS{}, logger, func(a string) { addrCh <- a }) }()
	var addr string
	select {
	case addr = <-addrCh:
	case err := <-errCh:
		t.Fatalf("Run: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("not listening within 5s")
	}

	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/events", nil)
	req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("GET /api/events = %d %v", resp.StatusCode, resp.Header)
	}
	body := bufio.NewReader(resp.Body)
	if line, err := body.ReadString('\n'); err != nil || line != "event: hello\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}

	began := time.Now()
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if d := time.Since(began); d >= shutdownTimeout {
			t.Fatalf("Run took %v to stop", d)
		}
	case <-time.After(shutdownTimeout):
		t.Fatal("Run did not stop within the shutdown timeout")
	}
	// The stream has ended.
	if _, err := io.Copy(io.Discard, body); err != nil {
		t.Fatalf("stream ended with %v", err)
	}
}
