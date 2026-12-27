// Package authn authenticates HTTP requests: API key header or session cookie.
package authn

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/account"
)

// CookieName is the session cookie.
const CookieName = "yalkos_session"

const sessionMaxAge = 30 * 24 * time.Hour

// GatedPath is the only path open to a session whose user has to set up
// two-factor authentication first: the native GraphQL endpoint, which limits
// such a session to the setup itself.
const GatedPath = "/api/graphql"

// Authenticator resolves credentials to users (implemented by account.Service).
type Authenticator interface {
	UserByAPIKey(ctx context.Context, key string) (account.User, error)
	UserBySession(ctx context.Context, token string) (account.User, error)
}

// Actor is the authenticated caller of a request.
type Actor struct {
	User account.User
	// Via is "api_key" or "session".
	Via string
	// SessionToken is set when Via == "session" (needed for logout and password change).
	SessionToken string
	// TwoFactorGated: this session's user has to set up two-factor
	// authentication before doing anything else. Never set for API keys.
	TwoFactorGated bool
}

type ctxKey int

const (
	actorKey ctxKey = iota
	cookieKey
	ipKey
)

// ActorFrom returns the authenticated caller, if any.
func ActorFrom(ctx context.Context) (*Actor, bool) {
	a, ok := ctx.Value(actorKey).(*Actor)
	return a, ok && a != nil
}

// ClientIP returns the client IP of the request (used for rate limits): the
// connection peer, or the address a trusted proxy reports in X-Forwarded-For.
func ClientIP(ctx context.Context) string {
	ip, _ := ctx.Value(ipKey).(string)
	return ip
}

type cookieWriter struct {
	w      http.ResponseWriter
	secure bool
}

// SetSessionCookie sets the session cookie on the current response.
func SetSessionCookie(ctx context.Context, token string) {
	if cw, ok := ctx.Value(cookieKey).(*cookieWriter); ok {
		http.SetCookie(cw.w, &http.Cookie{
			Name: CookieName, Value: token, Path: "/", MaxAge: int(sessionMaxAge.Seconds()),
			HttpOnly: true, Secure: cw.secure, SameSite: http.SameSiteLaxMode,
		})
	}
}

// ClearSessionCookie removes the session cookie in the browser.
func ClearSessionCookie(ctx context.Context) {
	if cw, ok := ctx.Value(cookieKey).(*cookieWriter); ok {
		http.SetCookie(cw.w, &http.Cookie{
			Name: CookieName, Value: "", Path: "/", MaxAge: -1,
			HttpOnly: true, Secure: cw.secure, SameSite: http.SameSiteLaxMode,
		})
	}
}

// Middleware puts the caller (if any) and its access.Viewer into the request context.
// An Authorization header always wins: an invalid key means "anonymous", the cookie
// is not consulted. Cookie-authenticated unsafe requests from a foreign Origin
// get 403 (CSRF defence on top of SameSite=Lax; also surfaces a wrong BASE_URL).
//
// A session that has to set up two-factor authentication gets 403 on every path
// but GatedPath, so a new route is closed to it by default.
//
// The client address is the connection peer unless the peer is inside a trusted
// prefix; then it is the last X-Forwarded-For entry, the address that proxy saw.
func Middleware(a Authenticator, baseURL *url.URL, logger *slog.Logger, trusted ...netip.Prefix) func(http.Handler) http.Handler {
	origin := baseURL.Scheme + "://" + baseURL.Host
	secure := baseURL.Scheme == "https"

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), cookieKey, &cookieWriter{w: w, secure: secure})
			ctx = context.WithValue(ctx, ipKey, clientIP(r.RemoteAddr, r.Header.Values("X-Forwarded-For"), trusted))

			var actor *Actor
			if h := r.Header.Get("Authorization"); h != "" {
				if key, ok := auth.ParseAuthorization(h); ok {
					u, err := a.UserByAPIKey(ctx, key)
					switch {
					case err == nil:
						actor = &Actor{User: u, Via: "api_key"}
					case !errors.Is(err, account.ErrUnauthenticated):
						logger.Error("api key lookup failed", slog.String("error", err.Error()))
					}
				}
			} else if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
				unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead
				if o := r.Header.Get("Origin"); unsafe && o != "" && !strings.EqualFold(o, origin) {
					logger.Warn("cross-origin request with session cookie rejected", slog.String("origin", o))
					forbidden(w, `{"error":"request origin does not match BASE_URL"}`)
					return
				}
				u, err := a.UserBySession(ctx, c.Value)
				switch {
				case err == nil:
					if u.TwoFactorGated && r.URL.Path != GatedPath {
						forbidden(w, `{"error":"two-factor authentication must be set up first"}`)
						return
					}
					actor = &Actor{User: u, Via: "session", SessionToken: c.Value, TwoFactorGated: u.TwoFactorGated}
				case !errors.Is(err, account.ErrUnauthenticated):
					logger.Error("session lookup failed", slog.String("error", err.Error()))
				}
			}
			if actor != nil {
				ctx = context.WithValue(ctx, actorKey, actor)
				ctx = access.WithViewer(ctx, access.Of(actor.User))
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// forbidden answers 403 with a JSON body.
func forbidden(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(body))
}

// clientIP returns the host of remoteAddr. When that peer is inside a trusted
// prefix and the last X-Forwarded-For line ends with an IP address, it returns
// that address instead: a trusted proxy appends the address it saw, so only the
// rightmost entry is not forgeable by the client. Anything unparseable falls
// back to the peer.
func clientIP(remoteAddr string, xff []string, trusted []netip.Prefix) string {
	peer, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		peer = remoteAddr
	}
	if len(xff) == 0 {
		return peer
	}
	pa, err := netip.ParseAddr(peer)
	// A zone ("fe80::1%eth0") never matches a prefix, so match without it; the
	// returned peer keeps it.
	if err != nil || !inPrefixes(pa.WithZone("").Unmap(), trusted) {
		return peer
	}
	last := xff[len(xff)-1]
	last = strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])
	client, err := netip.ParseAddr(last)
	if err != nil {
		return peer
	}
	return client.Unmap().String()
}

func inPrefixes(a netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
