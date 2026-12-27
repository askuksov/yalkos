package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/attachment"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store"
)

const indexHTML = "<html>app</html>"

func testUI() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte(indexHTML)},
		"assets/app.js": {Data: []byte("console.log(1)")},
	}
}

func text(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
}

func newTestRouter(t *testing.T, mod func(*Deps)) http.Handler {
	t.Helper()
	d := Deps{
		Ready:         func(context.Context) error { return nil },
		UI:            testUI(),
		NativeGraphQL: text("native"),
		LinearGraphQL: text("linear"),
		Logger:        slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
	if mod != nil {
		mod(&d)
	}
	return NewRouter(d)
}

func do(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func jsonBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var m map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestHealthz(t *testing.T) {
	rec := do(newTestRouter(t, nil), "GET", "/healthz")
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if b := jsonBody(t, rec); b["status"] != "ok" {
		t.Errorf("body = %v", b)
	}
}

func TestReadyzReady(t *testing.T) {
	rec := do(newTestRouter(t, nil), "GET", "/readyz")
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if b := jsonBody(t, rec); b["status"] != "ready" {
		t.Errorf("body = %v", b)
	}
}

func TestReadyzNotReady(t *testing.T) {
	cases := []struct {
		err    error
		public string
	}{
		{fmt.Errorf("%w: failed to connect to `user=yalkos database=yalkos`: dial tcp 10.0.0.5:5432", store.ErrDatabaseUnavailable), "database unavailable"},
		{fmt.Errorf("%w: current 0, latest 1", store.ErrMigrationsPending), "migrations pending"},
		{errors.New("something else at 10.0.0.5"), "not ready"},
	}
	for _, c := range cases {
		var logs bytes.Buffer
		h := newTestRouter(t, func(d *Deps) {
			d.Ready = func(context.Context) error { return c.err }
			d.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		})
		rec := do(h, "GET", "/readyz")
		if rec.Code != 503 {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		b := jsonBody(t, rec)
		if b["status"] != "not ready" || b["error"] != c.public {
			t.Errorf("body = %v, want error %q", b, c.public)
		}
		if strings.Contains(rec.Body.String(), "10.0.0.5") || strings.Contains(rec.Body.String(), "user=") {
			t.Errorf("response leaks details: %s", rec.Body.String())
		}
		if !strings.Contains(logs.String(), c.err.Error()) {
			t.Errorf("full error not logged; logs: %s", logs.String())
		}
	}
}

func TestGraphQLRouting(t *testing.T) {
	h := newTestRouter(t, nil)
	if got := do(h, "POST", "/api/graphql").Body.String(); got != "native" {
		t.Errorf("POST /api/graphql → %q, want native", got)
	}
	if got := do(h, "POST", "/graphql").Body.String(); got != "linear" {
		t.Errorf("POST /graphql → %q, want linear", got)
	}
}

func TestGraphQLMethodNotAllowed(t *testing.T) {
	h := newTestRouter(t, nil)
	for _, p := range []string{"/graphql", "/api/graphql"} {
		if rec := do(h, "GET", p); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s → %d, want 405", p, rec.Code)
		}
	}
}

func TestSPAIndexAndFallback(t *testing.T) {
	h := newTestRouter(t, nil)
	for _, p := range []string{"/", "/projects/YLK/issues"} {
		rec := do(h, "GET", p)
		if rec.Code != 200 || rec.Body.String() != indexHTML {
			t.Errorf("GET %s → %d %q", p, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", p, cc)
		}
	}
}

func TestSPAAsset(t *testing.T) {
	rec := do(newTestRouter(t, nil), "GET", "/assets/app.js")
	if rec.Code != 200 || rec.Body.String() != "console.log(1)" {
		t.Fatalf("→ %d %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", cc)
	}
}

func TestSPADoesNotCoverAPIOrAssets(t *testing.T) {
	h := newTestRouter(t, nil)

	rec := do(h, "GET", "/api/nope")
	if rec.Code != 404 {
		t.Errorf("GET /api/nope → %d, want 404", rec.Code)
	}
	if b := jsonBody(t, rec); b["error"] != "not found" {
		t.Errorf("GET /api/nope body = %v", b)
	}

	rec = do(h, "GET", "/assets/missing.js")
	if rec.Code != 404 || rec.Body.String() == indexHTML {
		t.Errorf("GET /assets/missing.js → %d %q, want 404 without index", rec.Code, rec.Body.String())
	}
}

func TestUINotBuilt(t *testing.T) {
	h := newTestRouter(t, func(d *Deps) { d.UI = fstest.MapFS{".gitkeep": {}} })
	rec := do(h, "GET", "/")
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "web UI is not built") {
		t.Errorf("GET / → %d %q", rec.Code, rec.Body.String())
	}
}

func TestRequestLogged(t *testing.T) {
	var buf bytes.Buffer
	h := newTestRouter(t, func(d *Deps) { d.Logger = slog.New(slog.NewJSONHandler(&buf, nil)) })
	do(h, "GET", "/")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d log lines, want 1: %q", len(lines), buf.String())
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["path"] != "/" || entry["status"] != float64(200) || entry["method"] != "GET" {
		t.Errorf("log entry = %v", entry)
	}
	if _, ok := entry["duration_ms"]; !ok {
		t.Errorf("log entry has no duration_ms: %v", entry)
	}
}

func TestGraphQLBodyLimit(t *testing.T) {
	h := newTestRouter(t, nil)
	for _, p := range []string{"/graphql", "/api/graphql"} {
		big := strings.NewReader(strings.Repeat("x", maxGraphQLBody+1))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", p, big))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("POST %s with %d bytes → %d, want 413", p, maxGraphQLBody+1, rec.Code)
		}
	}
}

func TestGraphQLBodyLimitUnknownLength(t *testing.T) {
	// Chunked body (no Content-Length): the handler must not be able to read past the limit.
	var read int64
	h := newTestRouter(t, func(d *Deps) {
		d.LinearGraphQL = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			read, _ = io.Copy(io.Discard, r.Body)
		})
	})
	req := httptest.NewRequest("POST", "/graphql", io.MultiReader(strings.NewReader(strings.Repeat("x", maxGraphQLBody+10))))
	req.ContentLength = -1
	h.ServeHTTP(httptest.NewRecorder(), req)
	if read > maxGraphQLBody {
		t.Errorf("handler read %d bytes, limit is %d", read, maxGraphQLBody)
	}
}

func TestAuthMiddlewareOnlyOnGraphQL(t *testing.T) {
	h := newTestRouter(t, func(d *Deps) {
		d.Auth = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Auth-Seen", "1")
				next.ServeHTTP(w, r)
			})
		}
	})
	for _, p := range []string{"/graphql", "/api/graphql"} {
		if rec := do(h, "POST", p); rec.Header().Get("X-Auth-Seen") != "1" {
			t.Errorf("POST %s not wrapped by auth middleware", p)
		}
	}
	for _, p := range []string{"/healthz", "/", "/assets/app.js"} {
		if rec := do(h, "GET", p); rec.Header().Get("X-Auth-Seen") != "" {
			t.Errorf("GET %s wrapped by auth middleware", p)
		}
	}
}

func TestInviteTokenNotLogged(t *testing.T) {
	var buf bytes.Buffer
	h := newTestRouter(t, func(d *Deps) { d.Logger = slog.New(slog.NewJSONHandler(&buf, nil)) })
	do(h, "GET", "/invite/SECRETtoken123")
	if strings.Contains(buf.String(), "SECRETtoken123") {
		t.Errorf("invite token in logs: %s", buf.String())
	}
	if !strings.Contains(buf.String(), `"path":"/invite/[redacted]"`) {
		t.Errorf("redacted path not logged: %s", buf.String())
	}
}

func TestResetTokenNotLogged(t *testing.T) {
	var buf bytes.Buffer
	h := newTestRouter(t, func(d *Deps) { d.Logger = slog.New(slog.NewJSONHandler(&buf, nil)) })
	do(h, "GET", "/reset-password/SECRETtoken456")
	do(h, "POST", "/reset-password/SECRETtoken789")
	if strings.Contains(buf.String(), "SECRETtoken") {
		t.Errorf("reset token in logs: %s", buf.String())
	}
	if strings.Count(buf.String(), `"path":"/reset-password/[redacted]"`) != 2 {
		t.Errorf("redacted path not logged: %s", buf.String())
	}
}

// The web app matches its routes case-insensitively, so these links work too.
func TestMixedCaseTokenPathsNotLogged(t *testing.T) {
	var buf bytes.Buffer
	h := newTestRouter(t, func(d *Deps) { d.Logger = slog.New(slog.NewJSONHandler(&buf, nil)) })
	do(h, "GET", "/RESET-PASSWORD/SECRETtoken1")
	do(h, "GET", "/Invite/SECRETtoken2")
	if strings.Contains(buf.String(), "SECRETtoken") {
		t.Errorf("token in logs: %s", buf.String())
	}
	for _, p := range []string{`"path":"/reset-password/[redacted]"`, `"path":"/invite/[redacted]"`} {
		if !strings.Contains(buf.String(), p) {
			t.Errorf("%s not logged: %s", p, buf.String())
		}
	}
}

func TestReferrerPolicy(t *testing.T) {
	h := newTestRouter(t, nil)
	for _, p := range []string{"/", "/invite/abc", "/reset-password/abc", "/healthz"} {
		if got := do(h, "GET", p).Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("GET %s Referrer-Policy = %q, want no-referrer", p, got)
		}
	}
}

func TestWellKnownAndSubpathsNotFound(t *testing.T) {
	h := newTestRouter(t, nil)
	for _, c := range []struct{ method, path string }{
		{"GET", "/.well-known/oauth-protected-resource"},
		{"GET", "/.well-known/oauth-protected-resource/mcp"},
		{"POST", "/mcp/x"},
	} {
		rec := do(h, c.method, c.path)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s status = %d, want 404", c.method, c.path, rec.Code)
			continue
		}
		if b := jsonBody(t, rec); b["error"] != "not found" {
			t.Errorf("%s %s body = %v", c.method, c.path, b)
		}
	}
}

// keyAuth accepts only the API key "yal_api_good".
type keyAuth struct{}

func (keyAuth) UserByAPIKey(_ context.Context, key string) (account.User, error) {
	if key == "yal_api_good" {
		return account.User{ID: uuid.New(), Name: "Agent"}, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

func (keyAuth) UserBySession(context.Context, string) (account.User, error) {
	return account.User{}, account.ErrUnauthenticated
}

func TestMCPRouteWired(t *testing.T) {
	base, _ := url.Parse("http://yalkos.test")
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	mcp := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h := newTestRouter(t, func(d *Deps) {
		d.MCP = mcp
		d.BaseURL = base
		d.Auth = authn.Middleware(keyAuth{}, base, logger)
	})
	send := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer yal_api_good")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := send("POST"); rec.Code != http.StatusNoContent {
		t.Errorf("POST /mcp status = %d, want 204", rec.Code)
	}
	rec := send("GET")
	if rec.Code != http.StatusMethodNotAllowed || strings.Contains(rec.Body.String(), indexHTML) {
		t.Errorf("GET /mcp = %d %q, want 405 from the handler", rec.Code, rec.Body.String())
	}
	if rec := do(h, "POST", "/mcp"); rec.Code != http.StatusUnauthorized {
		t.Errorf("POST /mcp without key status = %d, want 401", rec.Code)
	}
}

// sessionKeyAuth accepts the API key "yal_api_good" and the session "good".
type sessionKeyAuth struct{ keyAuth }

func (sessionKeyAuth) UserBySession(_ context.Context, token string) (account.User, error) {
	if token == "good" {
		return account.User{ID: uuid.New(), Name: "Human"}, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

func TestRouterMarksChannels(t *testing.T) {
	base, _ := url.Parse("http://yalkos.test")
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	var got live.Origin
	record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = live.OriginFrom(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	h := newTestRouter(t, func(d *Deps) {
		d.NativeGraphQL = record
		d.LinearGraphQL = record
		d.MCP = record
		d.BaseURL = base
		d.Auth = authn.Middleware(sessionKeyAuth{}, base, logger)
	})
	const client = "0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		name, path string
		key        bool
		want       live.Origin
	}{
		{"native graphql with key", "/api/graphql", true, live.Origin{Via: "api"}},
		{"linear graphql with key", "/graphql", true, live.Origin{Via: "api"}},
		{"mcp with key", "/mcp", true, live.Origin{Via: "mcp"}},
		{"native graphql with session", "/api/graphql", false, live.Origin{Via: "web", Client: client}},
	} {
		got = live.Origin{}
		req := httptest.NewRequest(http.MethodPost, c.path, nil)
		req.Header.Set("X-Yalkos-Client", client)
		if c.key {
			req.Header.Set("Authorization", "Bearer yal_api_good")
		} else {
			req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: "good"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Errorf("%s: status = %d, want 204", c.name, rec.Code)
			continue
		}
		if got != c.want {
			t.Errorf("%s: origin = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// gatedAuth knows one user who has to set up two-factor authentication, by the
// session "gated" and by the API key "yal_api_gated".
type gatedAuth struct{}

var gatedUser = account.User{ID: uuid.New(), Name: "Gated", TwoFactorGated: true}

func (gatedAuth) UserByAPIKey(_ context.Context, key string) (account.User, error) {
	if key == "yal_api_gated" {
		return gatedUser, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

func (gatedAuth) UserBySession(_ context.Context, token string) (account.User, error) {
	if token == "gated" {
		return gatedUser, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

func TestGatedSessionRejectedOutsideNativeGraphQL(t *testing.T) {
	base, _ := url.Parse("http://yalkos.test")
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := newTestRouter(t, func(d *Deps) {
		d.MCP = text("mcp")
		d.Events = text("events")
		// The requests below fail validation before the service needs storage.
		d.Attachments = &attachment.Service{}
		d.BaseURL = base
		d.Auth = authn.Middleware(gatedAuth{}, base, logger)
	})
	send := func(method, path string, key bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if key {
			req.Header.Set("Authorization", "Bearer yal_api_gated")
		} else {
			req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: "gated"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/graphql"},
		{"POST", "/api/attachments"},
		{"GET", "/api/attachments/x/y"},
		{"GET", "/api/events"},
		{"POST", "/mcp"},
	} {
		if rec := send(c.method, c.path, false); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with a gated session → %d %q, want 403", c.method, c.path, rec.Code, rec.Body.String())
		}
		if rec := send(c.method, c.path, true); rec.Code == http.StatusForbidden {
			t.Errorf("%s %s with an API key → 403 %q", c.method, c.path, rec.Body.String())
		}
	}
	if rec := send("POST", "/api/graphql", false); rec.Code != http.StatusOK || rec.Body.String() != "native" {
		t.Errorf("POST /api/graphql with a gated session → %d %q, want the handler", rec.Code, rec.Body.String())
	}
}
