package app_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/app"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
)

var quiet = slog.New(slog.NewJSONHandler(io.Discard, nil))

type started struct {
	addr  string
	errCh chan error
}

// start runs app.Run in the background and waits until it listens.
func start(ctx context.Context, t *testing.T, cfg config.Config) started {
	t.Helper()
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	ui := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	go func() { errCh <- app.Run(ctx, cfg, ui, quiet, func(a string) { addrCh <- a }) }()
	select {
	case a := <-addrCh:
		return started{addr: a, errCh: errCh}
	case err := <-errCh:
		t.Fatalf("Run returned before listening: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not start listening within 5s")
	}
	return started{}
}

func get(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestRunServesAndReady(t *testing.T) {
	url, _ := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := start(ctx, t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()})
	if code := get(t, "http://"+s.addr+"/readyz"); code != 200 {
		t.Errorf("/readyz = %d, want 200", code)
	}
	if code := get(t, "http://"+s.addr+"/healthz"); code != 200 {
		t.Errorf("/healthz = %d, want 200", code)
	}
}

func TestRunServesAttachments(t *testing.T) {
	url, _ := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := filepath.Join(t.TempDir(), "data")
	s := start(ctx, t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: dir, MaxUploadMB: 1})
	resp, err := http.Post("http://"+s.addr+"/api/attachments", "multipart/form-data; boundary=x", strings.NewReader("--x--"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST /api/attachments = %d, want 401", resp.StatusCode)
	}
	for _, d := range []string{dir, filepath.Join(dir, "blobs"), filepath.Join(dir, "tmp")} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", d, info, err)
		}
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	url, _ := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())

	s := start(ctx, t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()})
	cancel()
	select {
	case err := <-s.errCh:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop within 10s")
	}
}

func TestRunFailsOnBadDatabase(t *testing.T) {
	var listened atomic.Bool
	done := make(chan error, 1)
	cfg := config.Config{DatabaseURL: "postgres://u:p@127.0.0.1:1/x?sslmode=disable", ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
	go func() {
		done <- app.Run(context.Background(), cfg, fstest.MapFS{}, quiet, func(string) { listened.Store(true) })
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run = nil, want error")
		}
		if listened.Load() {
			t.Error("onListen called despite DB failure")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Run did not fail within 6s")
	}
}

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.String() }

func runAndCaptureLogs(t *testing.T, cfg config.Config) string {
	t.Helper()
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run(ctx, cfg, fstest.MapFS{}, logger, func(a string) { addrCh <- a }) }()
	select {
	case <-addrCh:
	case err := <-errCh:
		t.Fatalf("Run: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("not listening within 5s")
	}
	cancel()
	<-errCh
	return logs.String()
}

func TestRunLogsSetupCode(t *testing.T) {
	url, _ := testdb.New(t)
	logs := runAndCaptureLogs(t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()})
	if !strings.Contains(logs, `"msg":"setup required"`) {
		t.Fatalf("no setup log: %s", logs)
	}
	if !regexp.MustCompile(`/setup\?code=[ABCDEFGHJKMNPQRSTUVWXYZ2-9]{8}"`).MatchString(logs) {
		t.Errorf("setup URL with 8-char code not logged: %s", logs)
	}
}

func TestRunNoSetupLogAfterSetup(t *testing.T) {
	url, pool := testdb.New(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	svc := account.New(pool, time.Now, "http://localhost:8080")
	_ = svc.RefreshSetupCode(ctx)
	if _, _, err := svc.Setup(ctx, account.SetupInput{Code: svc.SetupCode(), WorkspaceName: "W", Name: "O",
		Email: "o@example.com", Password: "owner-password"}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if logs := runAndCaptureLogs(t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}); strings.Contains(logs, "setup required") {
		t.Errorf("setup log after setup: %s", logs)
	}
}

// TestRunRateLimitsAPIKeys: one bucket per user across endpoints; sessions
// and anonymous requests are not limited.
func TestRunRateLimitsAPIKeys(t *testing.T) {
	url, pool := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	svc := account.New(pool, time.Now, "http://localhost:8080")
	_ = svc.RefreshSetupCode(ctx)
	owner, _, err := svc.Setup(ctx, account.SetupInput{Code: svc.SetupCode(), WorkspaceName: "W", Name: "O",
		Email: "o@example.com", Password: "owner-password"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := svc.CreateAPIKey(ctx, owner, "k")
	if err != nil {
		t.Fatal(err)
	}
	s := start(ctx, t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir(), APIRateLimit: 2})
	post := func(path, auth string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://"+s.addr+path, strings.NewReader(`{"query":"{ viewer { id } }"}`))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	for range 3 {
		if r := post("/graphql", ""); r.StatusCode != 200 || r.Header.Get("X-RateLimit-Requests-Limit") != "" {
			t.Fatalf("anonymous: %d %v", r.StatusCode, r.Header)
		}
	}
	if r := post("/graphql", key); r.StatusCode != 200 || r.Header.Get("X-RateLimit-Requests-Remaining") != "1" {
		t.Fatalf("1st key request: %d %v", r.StatusCode, r.Header)
	}
	if r := post("/api/graphql", "Bearer "+key); r.StatusCode != 200 || r.Header.Get("X-RateLimit-Requests-Remaining") != "0" {
		t.Fatalf("2nd key request: %d %v", r.StatusCode, r.Header)
	}
	// The wait is a range, not an exact value: a runner pause lowers the rounded wait.
	r := post("/mcp", key)
	wait, err := strconv.Atoi(r.Header.Get("Retry-After"))
	if r.StatusCode != http.StatusTooManyRequests || err != nil || wait < 1 || wait > 1800 {
		t.Fatalf("3rd key request on /mcp: %d %v", r.StatusCode, r.Header)
	}
}

// TestRunWarnsLocalEmailLinks: with email on, a local BASE_URL is logged as a
// warning (links in emails would not work elsewhere); without SMTP, or with a
// public BASE_URL, nothing is said.
func TestRunWarnsLocalEmailLinks(t *testing.T) {
	const warning = "links in emails point to a local address"
	smtp := config.SMTP{Host: "127.0.0.1", Port: 1, TLS: config.SMTPNoTLS, From: "yalkos@example.com"}
	public, err := neturl.Parse("https://tracker.example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		cfg  config.Config
		want bool
	}{
		{"local", config.Config{SMTP: smtp}, true},
		{"public", config.Config{SMTP: smtp, BaseURL: public}, false},
		{"email off", config.Config{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			url, _ := testdb.New(t)
			cfg := c.cfg
			cfg.DatabaseURL, cfg.ListenAddr, cfg.DataDir = url, "127.0.0.1:0", t.TempDir()
			logs := runAndCaptureLogs(t, cfg)
			if got := strings.Contains(logs, warning); got != c.want {
				t.Errorf("warning logged = %v, want %v: %s", got, c.want, logs)
			}
			if c.want && !strings.Contains(logs, `"base_url":"http://localhost:8080"`) {
				t.Errorf("warning without base_url: %s", logs)
			}
		})
	}
}

// TestRunFailsWaitingEmailWhenOff: a message left waiting by a run with email
// on is failed at a start without SMTP, and the count is logged.
func TestRunFailsWaitingEmailWhenOff(t *testing.T) {
	url, pool := testdb.New(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	svc := account.New(pool, time.Now, "http://localhost:8080")
	_ = svc.RefreshSetupCode(ctx)
	owner, _, err := svc.Setup(ctx, account.SetupInput{Code: svc.SetupCode(), WorkspaceName: "W", Name: "O",
		Email: "o@example.com", Password: "owner-password"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := svc.CreateInvite(ctx, owner, account.RoleMember, 7, "new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO email_messages (kind, recipient, subject, body_text, body_html,
		invite_id, status, created_at) VALUES ('invite', 'new@example.com', 'S', 't', 'h', $1, 'pending', now())`,
		inv.ID); err != nil {
		t.Fatal(err)
	}
	logs := runAndCaptureLogs(t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()})
	var status, lastError string
	var body *string
	if err := pool.QueryRow(ctx, `SELECT status, last_error, body_text FROM email_messages WHERE invite_id = $1`,
		inv.ID).Scan(&status, &lastError, &body); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || lastError != "email is not configured" || body != nil {
		t.Errorf("message = %s, %q, body %v; want failed, email is not configured, no body", status, lastError, body)
	}
	if !strings.Contains(logs, `"count":1`) || !strings.Contains(logs, "email is not configured") {
		t.Errorf("no count logged: %s", logs)
	}
}

func TestRunRefusesUnreadableSecretKey(t *testing.T) {
	url, _ := testdb.New(t)
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("too short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{"malformed": path, "missing": path + ".none"} {
		t.Run(name, func(t *testing.T) {
			// The timeout only matters if the server starts after all.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := app.Run(ctx, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir(), SecretKeyFile: file},
				fstest.MapFS{}, quiet, func(string) { cancel() })
			if err == nil || !strings.Contains(err.Error(), "SECRET_KEY_FILE") {
				t.Errorf("Run = %v, want an error naming SECRET_KEY_FILE", err)
			}
		})
	}
}
