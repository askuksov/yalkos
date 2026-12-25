package gitlink

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/githost"
	"github.com/askuksov/yalkos/internal/store/q"
)

// ReceiveResult is what happened to an incoming request.
type ReceiveResult int

// Receive results.
const (
	// Accepted: stored and queued.
	Accepted ReceiveResult = iota + 1
	// Duplicate: the delivery was received before; nothing changed.
	Duplicate
	// Ignored: an event type Yalkos does not use; logged without its body.
	Ignored
	// Rejected: the signature does not match; logged without its body.
	Rejected
	// Unknown: no such connection, or it is disabled; nothing stored.
	Unknown
	// Limited: a verified event or ping over the connection's hourly budget;
	// for events only a note per hour is stored, for pings nothing.
	Limited
)

const (
	statusPending   = "pending"
	statusProcessed = "processed"
	statusIgnored   = "ignored"
	statusRejected  = "rejected"
	statusFailed    = "failed"
	statusLimited   = "limited"

	limitedNote = "over the hourly limit; some events were dropped"

	maxEventName  = 100
	maxDeliveryID = 200
	maxErrorText  = 1000
)

// cleanText keeps printable characters of untrusted text, at most limit.
func cleanText(v string, limit int) string {
	var b strings.Builder
	n := 0
	for _, r := range v {
		if n == limit {
			break
		}
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// Receive checks and stores one webhook request of a connection. Only a
// verified event of a handled type is queued; the request is answered before
// it is processed.
func (s *Service) Receive(ctx context.Context, connID uuid.UUID, h http.Header, body []byte) (ReceiveResult, error) {
	// A git host acts for the workspace: it sees every project.
	ctx = access.WithViewer(ctx, access.System)
	var res ReceiveResult
	// The hourly note is spent only by a transaction that commits: a token
	// taken by an attempt that rolled back is given back.
	noteTaken := false
	refundNote := func() {
		if noteTaken {
			s.limited.Refund(connID)
			noteTaken = false
		}
	}
	err := kit.InTxWith(ctx, s.pool, s.q, func(tx pgx.Tx, db *q.Queries) error {
		res = 0
		refundNote()
		c, err := db.GetGitConnectionForReceive(ctx, connID)
		if errors.Is(err, pgx.ErrNoRows) {
			res = Unknown
			return nil
		}
		if err != nil {
			return fmt.Errorf("get git connection: %w", err)
		}
		p, ok := githost.Lookup(c.Provider)
		if !c.Enabled || !ok {
			res = Unknown
			return nil
		}
		now := s.opts.Now()
		eventType := cleanText(p.EventType(h), maxEventName)
		ev := q.InsertGitEventParams{ConnectionID: c.ID, Event: eventType, ReceivedAt: now}
		verified := p.Verify(c.Secret, h, body)
		pinger, ok := p.(githost.Pinger)
		ping := verified && ok && pinger.IsPing(eventType)
		// Separate budgets: forged requests and pings cannot use up the genuine
		// one, and only a few forged ones are logged. A ping over its budget is
		// dropped without a trace.
		switch {
		case !verified && !s.rejected.Take(c.ID).Allowed:
			res = Rejected
			return nil
		case ping && !s.pings.Take(c.ID).Allowed:
			res = Limited
			return nil
		case verified && !ping && !s.events.Take(c.ID).Allowed:
			res = Limited
			// One note per hour; the rest of the dropped events leave no trace.
			if !s.limited.Take(c.ID).Allowed {
				return nil
			}
			noteTaken = true
			slog.Warn("git events over the hourly limit", "connection", c.ID)
			note := limitedNote
			ev.Status, ev.Error = statusLimited, &note
			if _, err := db.InsertGitEvent(ctx, ev); err != nil {
				return fmt.Errorf("insert limited git event: %w", err)
			}
			return nil
		}
		if err := db.TouchGitConnection(ctx, q.TouchGitConnectionParams{ID: c.ID, Now: &now}); err != nil {
			return fmt.Errorf("touch git connection: %w", err)
		}
		switch {
		case !verified:
			// No delivery id: an unsigned request must not block the genuine delivery.
			ev.Status, res = statusRejected, Rejected
		case ping:
			reason := "ping"
			ev.Status, ev.Error, res = statusIgnored, &reason, Ignored
			ev.DeliveryID = deliveryID(p, h)
		case !p.Handles(eventType):
			reason := githost.ReasonEventNotHandled
			ev.Status, ev.Error, res = statusIgnored, &reason, Ignored
			ev.DeliveryID = deliveryID(p, h)
		default:
			ev.Status, res = statusPending, Accepted
			ev.DeliveryID, ev.Payload = deliveryID(p, h), body
		}
		id, err := db.InsertGitEvent(ctx, ev)
		if errors.Is(err, pgx.ErrNoRows) {
			res = Duplicate
			return nil
		}
		if err != nil {
			return fmt.Errorf("insert git event: %w", err)
		}
		if res != Accepted {
			return nil
		}
		if _, err := s.opts.Queue.InsertTx(ctx, tx, ApplyArgs{EventID: id}, nil); err != nil {
			return fmt.Errorf("queue git event: %w", err)
		}
		return nil
	})
	if err != nil {
		refundNote()
		return 0, err
	}
	return res, nil
}

func deliveryID(p githost.Provider, h http.Header) *string {
	id := cleanText(p.DeliveryID(h), maxDeliveryID)
	if id == "" {
		return nil
	}
	return &id
}
