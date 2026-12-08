package ratelimit

import (
	"crypto/sha256"
	"sync"
	"time"
)

// Attempts allows at most max counted attempts per key within window. A slot
// is reserved before the (slow) check runs, so parallel requests cannot all
// pass the limit at once. Keys are hashed to a fixed size.
type Attempts struct {
	mu        sync.Mutex
	max       int
	window    time.Duration
	keys      map[[32]byte]*attempts
	lastSweep time.Time
	now       func() time.Time
}

type attempts struct {
	counted  []time.Time
	inflight int
}

// NewAttempts returns a limiter of limit counted attempts per key and window.
func NewAttempts(limit int, window time.Duration, now func() time.Time) *Attempts {
	return &Attempts{max: limit, window: window, keys: map[[32]byte]*attempts{}, now: now}
}

// Reserve takes a slot for one attempt; false means the key is rate limited.
func (l *Attempts) Reserve(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)
	k := sha256.Sum256([]byte(key))
	a := l.keys[k]
	if a == nil {
		a = &attempts{}
		l.keys[k] = a
	}
	a.prune(now, l.window)
	if len(a.counted)+a.inflight >= l.max {
		return false
	}
	a.inflight++
	return true
}

// Finish releases a reserved slot; counted attempts (failures, or every
// attempt where each one counts) stay against the key for window.
func (l *Attempts) Finish(key string, counted bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.keys[sha256.Sum256([]byte(key))]
	if a == nil {
		return
	}
	if a.inflight > 0 {
		a.inflight--
	}
	if counted {
		a.counted = append(a.counted, l.now())
	}
}

func (a *attempts) prune(now time.Time, window time.Duration) {
	i := 0
	for i < len(a.counted) && now.Sub(a.counted[i]) >= window {
		i++
	}
	a.counted = a.counted[i:]
}

// sweep drops idle keys, at most once a minute.
func (l *Attempts) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < time.Minute {
		return
	}
	l.lastSweep = now
	for k, a := range l.keys {
		a.prune(now, l.window)
		if len(a.counted) == 0 && a.inflight == 0 {
			delete(l.keys, k)
		}
	}
}
