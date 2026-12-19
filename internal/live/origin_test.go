package live_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/live"
)

const goodClient = "0123456789abcdef0123456789abcdef"

// stubAuth accepts the API key "yal_api_good" and the session token "good".
type stubAuth struct{}

func (stubAuth) UserByAPIKey(_ context.Context, key string) (account.User, error) {
	if key == "yal_api_good" {
		return account.User{}, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

func (stubAuth) UserBySession(_ context.Context, token string) (account.User, error) {
	if token == "good" {
		return account.User{}, nil
	}
	return account.User{}, account.ErrUnauthenticated
}

// markAs sends a request authenticated as kind ("session", "api_key" or ""
// for nobody) through authn then Mark, and returns the origin the handler saw.
func markAs(t *testing.T, kind, keyChannel, client string) live.Origin {
	t.Helper()
	base, _ := url.Parse("http://yalkos.test")
	auth := authn.Middleware(stubAuth{}, base, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	var got live.Origin
	inner := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = live.OriginFrom(r.Context())
	})
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	switch kind {
	case "session":
		req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: "good"})
	case "api_key":
		req.Header.Set("Authorization", "Bearer yal_api_good")
	}
	if client != "" {
		req.Header.Set("X-Yalkos-Client", client)
	}
	auth(live.Mark(keyChannel)(inner)).ServeHTTP(httptest.NewRecorder(), req)
	return got
}

func TestMarkSessionTakesClient(t *testing.T) {
	got := markAs(t, "session", "api", goodClient)
	if got.Via != "web" || got.Client != goodClient {
		t.Errorf("origin = %+v, want web with client", got)
	}
}

func TestMarkRejectsBadClient(t *testing.T) {
	for _, c := range []string{"abc", "0123456789ABCDEF0123456789ABCDEF", goodClient + "0", "0123456789abcdef0123456789abcdeg"} {
		got := markAs(t, "session", "api", c)
		if got.Via != "web" || got.Client != "" {
			t.Errorf("client %q: origin = %+v, want web with no client", c, got)
		}
	}
}

func TestMarkAPIKeyChannel(t *testing.T) {
	got := markAs(t, "api_key", "mcp", goodClient)
	if got.Via != "mcp" || got.Client != "" {
		t.Errorf("origin = %+v, want mcp without client", got)
	}
}

func TestMarkNoActorUnchanged(t *testing.T) {
	var got live.Origin
	inner := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = live.OriginFrom(r.Context()) })
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req = req.WithContext(live.WithOrigin(req.Context(), live.Origin{Via: "github"}))
	live.Mark("api")(inner).ServeHTTP(httptest.NewRecorder(), req)
	if got.Via != "github" {
		t.Errorf("origin = %+v, want unchanged github", got)
	}
}
