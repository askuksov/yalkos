// Package httpapi wires HTTP routes: health checks, both GraphQL endpoints,
// file uploads and downloads, the live event stream, and the web UI.
package httpapi

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/askuksov/yalkos/internal/domain/attachment"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/mcpserver"
)

// maxGraphQLBody caps GraphQL request bodies (1 MiB) so one request cannot exhaust memory.
const maxGraphQLBody = 1 << 20

// Deps are the handlers and services the router needs.
type Deps struct {
	// Ready reports whether the app can serve traffic (DB reachable, migrations applied).
	Ready func(context.Context) error
	// UI is the built web app (index.html + assets/).
	UI fs.FS
	// NativeGraphQL serves /api/graphql, LinearGraphQL serves /graphql.
	NativeGraphQL http.Handler
	LinearGraphQL http.Handler
	Logger        *slog.Logger
	// Auth wraps the GraphQL and file endpoints with request authentication (nil = none).
	Auth func(http.Handler) http.Handler
	// Attachments serves file uploads and downloads (nil = no file routes).
	Attachments *attachment.Service
	// MCP serves /mcp for AI agents (nil = no endpoint); it is wrapped by
	// mcpserver.Guard with BaseURL and Auth.
	MCP     http.Handler
	BaseURL *url.URL
	// Git receives webhooks of git hostings on /api/git/{id} (nil = no endpoint).
	Git GitReceiver
	// Events serves GET /api/events, the live event stream of signed-in
	// browsers; it is wrapped by Auth (nil = no endpoint).
	Events http.Handler
}

// NewRouter returns the root HTTP handler.
func NewRouter(d Deps) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthz)
	mux.Handle("GET /readyz", readyz(d.Ready, d.Logger))

	authWrap := d.Auth
	if authWrap == nil {
		authWrap = func(h http.Handler) http.Handler { return h }
	}
	mux.Handle("/api/graphql", postOnly(authWrap(live.Mark("api")(d.NativeGraphQL))))
	mux.Handle("/graphql", postOnly(authWrap(live.Mark("api")(d.LinearGraphQL))))
	if d.Attachments != nil {
		mux.Handle("POST /api/attachments", authWrap(live.Mark("api")(upload(d.Attachments, d.Logger))))
		mux.Handle("GET /api/attachments/{id}/{name}", authWrap(download(d.Attachments, d.Logger)))
	}
	if d.Git != nil {
		mux.Handle("/api/git/{id}", gitHook(d.Git, d.Logger))
	}
	if d.Events != nil {
		mux.Handle("GET /api/events", authWrap(d.Events))
	}
	notFound := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	mux.Handle("/api/", notFound)
	// The SDK answers 405 and 413 on /mcp itself.
	if d.MCP != nil {
		mux.Handle("/mcp", mcpserver.Guard(d.BaseURL, authWrap, live.Mark("mcp")(d.MCP)))
	}
	mux.Handle("/mcp/", notFound)
	// No OAuth metadata: clients probing it must get 404, not the web app.
	mux.Handle("/.well-known/", notFound)

	mux.Handle("GET /assets/", assets(d.UI))
	mux.Handle("/", spaIndex(d.UI))

	return logRequests(d.Logger, mux)
}

// postOnly rejects every method except POST with 405, so GET never falls through to the SPA,
// and caps the body at maxGraphQLBody (413 when the declared length is larger).
func postOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if r.ContentLength > maxGraphQLBody {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxGraphQLBody)
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
