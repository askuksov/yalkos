package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the connection (read deadlines, flushing).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// secretPaths are the page routes whose last segment is a secret token.
var secretPaths = []string{"/invite/", "/reset-password/"}

// logPath hides secrets carried in URL paths (invite and password reset
// tokens). The web app matches routes case-insensitively, so the prefix is
// compared the same way.
func logPath(p string) string {
	for _, prefix := range secretPaths {
		if len(p) >= len(prefix) && strings.EqualFold(p[:len(prefix)], prefix) {
			return prefix + "[redacted]"
		}
	}
	return p
}

// logRequests writes one JSON line per request; health checks go to debug to keep logs quiet.
func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// Invite and password reset links carry a secret token in the path;
		// keep it out of referrers.
		w.Header().Set("Referrer-Policy", "no-referrer")
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		level := slog.LevelInfo
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			level = slog.LevelDebug
		}
		logger.LogAttrs(context.Background(), level, "request",
			slog.String("method", r.Method),
			slog.String("path", logPath(r.URL.Path)),
			slog.Int("status", rec.status),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
		)
	})
}
