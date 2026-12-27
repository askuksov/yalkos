package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/account"
)

// Heartbeat is how often an idle stream gets a ping, which also checks that
// its session may still receive events.
const Heartbeat = 25 * time.Second

const (
	// writeTimeout bounds every write to a stream: a client that stops
	// reading loses its stream instead of holding it forever.
	writeTimeout = 10 * time.Second
	// checkTimeout bounds the session check; a check that takes longer ends
	// the stream.
	checkTimeout = 5 * time.Second
)

// SessionChecker tells whether a session is still valid (account.Service).
type SessionChecker interface {
	// UserBySession returns account.ErrUnauthenticated when the session is
	// gone or its user is disabled.
	UserBySession(ctx context.Context, token string) (account.User, error)
}

// Handler serves the live events to a signed-in browser as a server-sent
// event stream. It must run inside authentication; only session callers are
// served, API keys get 401. The stream starts with a hello telling the hub's
// epoch and latest number; each event carries "<epoch>:<seq>" as its id, and
// the client resumes after an id through Last-Event-ID or ?after=. A reset
// asks the client to reload everything. Every heartbeat sends a ping and ends
// the stream when the session is no longer valid, its user has to set up
// two-factor authentication, or the check takes over 5 s;
// a write that takes over 10 s ends it too.
func Handler(h *Hub, sessions SessionChecker, heartbeat time.Duration, logger *slog.Logger) http.Handler {
	return handler(h, sessions, heartbeat, writeTimeout, checkTimeout, logger)
}

func handler(h *Hub, sessions SessionChecker, heartbeat, writeTimeout, checkTimeout time.Duration, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := authn.ActorFrom(r.Context())
		if !ok || actor.Via != "session" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		after := r.Header.Get("Last-Event-ID")
		if after == "" {
			after = r.URL.Query().Get("after")
		}
		sub, err := h.Subscribe(actor.User.ID, after)
		switch {
		case errors.Is(err, ErrTooManyStreams):
			writeError(w, http.StatusTooManyRequests, "too many open event streams")
			return
		case errors.Is(err, ErrClosed):
			writeError(w, http.StatusServiceUnavailable, "server is shutting down")
			return
		case err != nil:
			logger.Error("live: subscribe", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		defer sub.Close()

		hd := w.Header()
		hd.Set("Content-Type", "text/event-stream")
		hd.Set("Cache-Control", "no-cache")
		hd.Set("X-Accel-Buffering", "no")
		if r.ProtoMajor == 1 {
			// The write deadlines stay on the connection, which must not
			// serve another request after the stream.
			hd.Set("Connection", "close")
		}
		w.WriteHeader(http.StatusOK)

		s := &sse{w: w, rc: http.NewResponseController(w), epoch: h.Epoch(), timeout: writeTimeout}
		// The end of the response is bounded like every other write.
		defer func() { _ = s.deadline() }()
		if !s.start(sub) {
			return
		}
		tick := time.NewTicker(heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case env, ok := <-sub.C:
				if !ok {
					// Closed by the hub: it is shutting down or this
					// stream fell behind (after a reset).
					return
				}
				if s.deadline() != nil || s.envelope(env) != nil || s.flush() != nil {
					return
				}
			case <-tick.C:
				ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
				u, err := sessions.UserBySession(ctx, actor.SessionToken)
				timedOut := ctx.Err() != nil
				cancel()
				if errors.Is(err, account.ErrUnauthenticated) || timedOut || u.TwoFactorGated {
					return
				}
				if err != nil {
					// The check is repeated at the next heartbeat.
					logger.Warn("live: session check", "err", err)
				}
				if s.deadline() != nil || s.ping() != nil || s.flush() != nil {
					return
				}
			}
		}
	})
}

// sse writes the frames of one stream.
type sse struct {
	w       io.Writer
	rc      *http.ResponseController
	epoch   string
	timeout time.Duration
}

// deadline gives the next write and flush s.timeout to finish.
func (s *sse) deadline() error { return s.rc.SetWriteDeadline(time.Now().Add(s.timeout)) }

// start writes the hello, then the reset or the replay of sub, and reports
// whether the stream can go on.
func (s *sse) start(sub *Sub) bool {
	hello, _ := json.Marshal(struct {
		Epoch string `json:"epoch"`
		Seq   uint64 `json:"seq"`
	}{s.epoch, sub.Seq})
	if s.deadline() != nil {
		return false
	}
	// A fresh or up-to-date stream gets the current number as the hello's
	// id, so that a reconnect resumes from it; a reset and replayed events
	// carry their own.
	var err error
	if !sub.Reset && len(sub.Replay) == 0 {
		_, err = fmt.Fprintf(s.w, "event: hello\nid: %s:%d\ndata: %s\n\n", s.epoch, sub.Seq, hello)
	} else {
		_, err = fmt.Fprintf(s.w, "event: hello\ndata: %s\n\n", hello)
	}
	if err != nil {
		return false
	}
	if sub.Reset {
		if s.reset(sub.Seq) != nil {
			return false
		}
	}
	for _, env := range sub.Replay {
		if s.envelope(env) != nil {
			return false
		}
	}
	return s.flush() == nil
}

// envelope writes env: an event, or a reset when it is one.
func (s *sse) envelope(env Envelope) error {
	if env.Event.Kind == KindReset {
		return s.reset(env.Seq)
	}
	_, err := fmt.Fprintf(s.w, "id: %s:%d\ndata: %s\n\n", s.epoch, env.Seq, env.Data)
	return err
}

// reset writes a reset numbered seq: resuming from it is valid, since the
// client reloads everything as of then.
func (s *sse) reset(seq uint64) error {
	_, err := fmt.Fprintf(s.w, "id: %s:%d\nevent: reset\ndata: {}\n\n", s.epoch, seq)
	return err
}

func (s *sse) ping() error {
	_, err := io.WriteString(s.w, ": ping\n\n")
	return err
}

func (s *sse) flush() error { return s.rc.Flush() }

// writeError answers with a JSON error like the rest of the API.
func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
