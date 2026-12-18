// Package livetest records the live events a test database delivers: a second
// connection listens on the live channel, so only events of committed
// transactions are seen, as in production.
package livetest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/live"
)

// quiet is how long Take waits for another event before it returns.
const quiet = 300 * time.Millisecond

// Listener holds a connection that listens on the live channel.
type Listener struct {
	conn *pgx.Conn
}

// Listen opens a connection to pool's database that listens on the live
// channel; it is closed when the test ends.
func Listen(t *testing.T, pool *pgxpool.Pool) *Listener {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, pool.Config().ConnString())
	if err != nil {
		t.Fatalf("livetest: connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	if _, err := conn.Exec(ctx, "LISTEN "+live.Channel); err != nil {
		t.Fatalf("livetest: LISTEN: %v", err)
	}
	return &Listener{conn: conn}
}

// Take returns the events delivered since the last Take, in commit order; it
// returns once no event arrived for a short while.
func (l *Listener) Take(t *testing.T) []live.Event {
	t.Helper()
	var out []live.Event
	for {
		ctx, cancel := context.WithTimeout(context.Background(), quiet)
		n, err := l.conn.WaitForNotification(ctx)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			return out
		}
		if err != nil {
			t.Fatalf("livetest: wait: %v", err)
		}
		var e live.Event
		if err := json.Unmarshal([]byte(n.Payload), &e); err != nil {
			t.Fatalf("livetest: payload %q: %v", n.Payload, err)
		}
		out = append(out, e)
	}
}
