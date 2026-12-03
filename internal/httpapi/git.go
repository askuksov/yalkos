package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
)

const (
	// maxGitBody caps webhook bodies from git hostings (10 MiB). The hourly
	// budget of a connection is kept by the receiver, after the signature check.
	maxGitBody = 10 << 20
	// maxGitInFlight caps the bodies held in memory at once (at most 320 MiB)
	// and maxGitPerConnection those of one connection, so a slow or busy
	// connection cannot block the others; requests beyond either get 503.
	maxGitInFlight      = 32
	maxGitPerConnection = 4
)

// gitBodyTimeout is how long a webhook body may take to arrive (a variable
// for tests).
var gitBodyTimeout = 10 * time.Second

// gitSlots counts the bodies in flight, in all and per connection.
type gitSlots struct {
	mu    sync.Mutex
	total int
	per   map[uuid.UUID]int
}

func (s *gitSlots) take(id uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= maxGitInFlight || s.per[id] >= maxGitPerConnection {
		return false
	}
	s.total++
	s.per[id]++
	return true
}

func (s *gitSlots) release(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total--
	if s.per[id]--; s.per[id] == 0 {
		delete(s.per, id)
	}
}

// GitReceiver takes webhooks of git hostings.
type GitReceiver interface {
	// Accepting reports that the connection exists and is enabled; checked
	// before the body is read.
	Accepting(ctx context.Context, connID uuid.UUID) (bool, error)
	Receive(ctx context.Context, connID uuid.UUID, h http.Header, body []byte) (gitlink.ReceiveResult, error)
}

func gitStatus(w http.ResponseWriter, code int, status string) {
	writeJSON(w, code, map[string]string{"status": status})
}

// connFromPath is the connection id of a webhook request.
func connFromPath(r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	return id, err == nil
}

// gitHook serves POST /api/git/{id}. It needs no login: the signature checked
// by the receiver is the authentication.
func gitHook(g GitReceiver, logger *slog.Logger) http.Handler {
	slots := &gitSlots{per: map[uuid.UUID]int{}}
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
		ok, err := g.Accepting(r.Context(), id)
		if err != nil {
			logger.Error("git webhook failed", slog.String("connection", id.String()), slog.String("error", err.Error()))
			gitStatus(w, http.StatusInternalServerError, "error")
			return
		}
		if !ok {
			gitStatus(w, http.StatusNotFound, "not_found")
			return
		}
		if !slots.take(id) {
			gitStatus(w, http.StatusServiceUnavailable, "busy")
			return
		}
		defer slots.release(id)
		if r.ContentLength > maxGitBody {
			gitStatus(w, http.StatusRequestEntityTooLarge, "too_large")
			return
		}
		// A body that trickles in must not hold its slot for long. The
		// recorder of tests cannot set a deadline; that error is ignored.
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(gitBodyTimeout))
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxGitBody))
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			gitStatus(w, http.StatusRequestEntityTooLarge, "too_large")
			return
		case errors.Is(err, os.ErrDeadlineExceeded):
			// The rest of the body is not waited for: the connection closes.
			w.Header().Set("Connection", "close")
			gitStatus(w, http.StatusRequestTimeout, "timeout")
			return
		case err != nil:
			gitStatus(w, http.StatusBadRequest, "bad_request")
			return
		}
		_ = rc.SetReadDeadline(time.Time{})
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
		case gitlink.Limited:
			gitStatus(w, http.StatusTooManyRequests, "limited")
		default:
			gitStatus(w, http.StatusNotFound, "not_found")
		}
	})
}
