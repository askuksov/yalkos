package live

import (
	"net/http"
	"regexp"

	"github.com/askuksov/yalkos/internal/authn"
)

// ClientHeader carries the id a browser tab gives itself.
const ClientHeader = "X-Yalkos-Client"

// clientID is the shape of a tab id: 32 lower-case hex digits.
var clientID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Mark labels the changes of a request with where they came from. It must run
// inside authentication: a session means the web app and keeps the tab id from
// ClientHeader when it is well formed; an API key means keyChannel and the
// header is ignored. A request without a caller keeps the origin it has.
func Mark(keyChannel string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a, ok := authn.ActorFrom(r.Context()); ok {
				var o Origin
				switch a.Via {
				case "session":
					o = Origin{Via: "web"}
					if c := r.Header.Get(ClientHeader); clientID.MatchString(c) {
						o.Client = c
					}
				case "api_key":
					o = Origin{Via: keyChannel}
				}
				if o.Via != "" {
					r = r.WithContext(WithOrigin(r.Context(), o))
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
