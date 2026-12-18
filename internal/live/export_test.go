package live

import (
	"log/slog"
	"net/http"
	"time"
)

// HandlerWith is Handler with the write and session check timeouts given.
func HandlerWith(h *Hub, sessions SessionChecker, heartbeat, writeTimeout, checkTimeout time.Duration, logger *slog.Logger) http.Handler {
	return handler(h, sessions, heartbeat, writeTimeout, checkTimeout, logger)
}

// SetRingSize changes how many events h keeps for resuming; call before Run.
func SetRingSize(h *Hub, n int) { h.ring = newRing(n) }

// OnListen makes h call f every time it starts listening; call before Run.
func OnListen(h *Hub, f func()) { h.onListen = f }

// OnDeliver makes h call f with the sequence number of every event it has
// handed to the subscribers; call before Run.
func OnDeliver(h *Hub, f func(seq uint64)) { h.onDeliver = f }
