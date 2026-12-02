package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/ratelimit"
)

const (
	// maxGitBody caps webhook bodies from git hostings (10 MiB).
	maxGitBody = 10 << 20
	// gitPerHour is the number of webhook requests a connection may send per hour.
	gitPerHour = 3600
)

// GitReceiver takes webhooks of git hostings.
type GitReceiver interface {
	Receive(ctx context.Context, connID uuid.UUID, h http.Header, body []byte) (gitlink.ReceiveResult, error)
}

func gitStatus(w http.ResponseWriter, code int, status string) {
	writeJSON(w, code, map[string]string{"status": status})
}

// connFromPath is the connection id of a webhook request, for the limiter.
func connFromPath(r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	return id, err == nil
}

// gitHook serves POST /api/git/{id}. It needs no login: the signature checked
// by the receiver is the authentication.
func gitHook(g GitReceiver, logger *slog.Logger) http.Handler {
	limited := ratelimit.Middleware(ratelimit.New(gitPerHour, time.Now), connFromPath)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			gitStatus(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		id, ok := connFromPath(r)
		if !ok {
			gitStatus(w, http.StatusNotFound, "not_found")
			return
		}
		limited(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > maxGitBody {
				gitStatus(w, http.StatusRequestEntityTooLarge, "too_large")
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxGitBody))
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				gitStatus(w, http.StatusRequestEntityTooLarge, "too_large")
				return
			}
			if err != nil {
				gitStatus(w, http.StatusBadRequest, "bad_request")
				return
			}
			res, err := g.Receive(r.Context(), id, r.Header, body)
			if err != nil {
				logger.Error("git webhook failed", slog.String("connection", id.String()), slog.String("error", err.Error()))
				gitStatus(w, http.StatusInternalServerError, "error")
				return
			}
			switch res {
			case gitlink.Accepted:
				gitStatus(w, http.StatusAccepted, "accepted")
			case gitlink.Duplicate:
				gitStatus(w, http.StatusAccepted, "duplicate")
			case gitlink.Ignored:
				gitStatus(w, http.StatusAccepted, "ignored")
			case gitlink.Rejected:
				gitStatus(w, http.StatusUnauthorized, "rejected")
			default:
				gitStatus(w, http.StatusNotFound, "not_found")
			}
		})).ServeHTTP(w, r)
	})
}
