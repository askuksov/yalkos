package email_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/jobs"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

// fakeSender records the messages it is given and returns scripted errors,
// one per call, then nil.
type fakeSender struct {
	mu   sync.Mutex
	sent []mail.Message
	errs []error
	// during, when set, runs inside Send, as if something else changed the
	// message while it was being sent.
	during func()
}

func (f *fakeSender) Send(_ context.Context, m mail.Message) error {
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, m)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return nil
}

func (f *fakeSender) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// clock is a settable time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

var start = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// recordingQueue passes jobs on to a River client and remembers the message
// of the last one.
type recordingQueue struct {
	email.Inserter
	mu   sync.Mutex
	last uuid.UUID
}

func (r *recordingQueue) InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	res, err := r.Inserter.InsertTx(ctx, tx, args, opts)
	if a, ok := args.(email.SendArgs); ok && err == nil {
		r.mu.Lock()
		r.last = a.MessageID
		r.mu.Unlock()
	}
	return res, err
}

func (r *recordingQueue) lastID() uuid.UUID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

type env struct {
	pool   *pgxpool.Pool
	queued *recordingQueue
	owner  uuid.UUID
	clock  *clock
	sender *fakeSender
	logs   *bytes.Buffer
	svc    *email.Service
	worker *email.Worker
}

func newEnv(t *testing.T, sender mail.Sender) env {
	t.Helper()
	pool, users, _ := testfx.New(t)
	c := &clock{t: start}
	logs := &bytes.Buffer{}
	svc := email.New(pool, email.Options{
		Sender: sender, BaseURL: "http://yalkos.test", Now: c.now,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	// A client that only queues; the tests work jobs by calling Work.
	inserter, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	queued := &recordingQueue{Inserter: inserter}
	svc.SetQueue(queued)
	fs, _ := sender.(*fakeSender)
	return env{
		pool: pool, queued: queued, owner: users.Owner.ID, clock: c, sender: fs, logs: logs, svc: svc,
		worker: &email.Worker{Service: svc},
	}
}

func message(to string) mail.Message {
	return mail.Message{To: to, Subject: "You are invited", Text: "Open the link", HTML: "<p>Open the link</p>"}
}

// queue stores o in its own transaction and returns the new message's id.
func (e env) queue(t *testing.T, o email.Outgoing) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		ok, err := e.svc.Queue(ctx, tx, q.New(e.pool).WithTx(tx), o)
		if err == nil && !ok {
			err = errors.New("Queue returned false with email on")
		}
		return err
	})
	if err != nil {
		t.Fatalf("Queue: %v", err)
	}
	id := e.queued.lastID()
	if id == uuid.Nil {
		t.Fatal("no job queued")
	}
	return id
}

func token() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

// invite creates an invite that expires in seven days of the test clock.
func (e env) invite(t *testing.T) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := e.pool.QueryRow(context.Background(), `INSERT INTO invites (token_hash, role, created_by, expires_at)
		VALUES ($1, 'member', $2, $3) RETURNING id`, token(), e.owner, e.clock.now().Add(7*24*time.Hour)).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// reset creates a password reset of the owner valid for an hour of the test clock.
func (e env) reset(t *testing.T) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	now := e.clock.now()
	err := e.pool.QueryRow(context.Background(), `INSERT INTO password_resets (user_id, token_hash, created_at, expires_at)
		VALUES ($1, $2, $3, $4) RETURNING id`, e.owner, token(), now, now.Add(time.Hour)).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

type row struct {
	status          string
	attempts        int
	bodyText        *string
	bodyHTML        *string
	lastError       *string
	lastAttemptAt   *time.Time
	nextAttemptAt   *time.Time
	finishedAt      *time.Time
	recipient, subj string
}

// get returns the message row; ok is false when it does not exist.
func (e env) get(t *testing.T, id uuid.UUID) (row, bool) {
	t.Helper()
	var r row
	err := e.pool.QueryRow(context.Background(), `SELECT status, attempts, body_text, body_html, last_error,
		last_attempt_at, next_attempt_at, finished_at, recipient, subject FROM email_messages WHERE id = $1`, id).
		Scan(&r.status, &r.attempts, &r.bodyText, &r.bodyHTML, &r.lastError, &r.lastAttemptAt, &r.nextAttemptAt,
			&r.finishedAt, &r.recipient, &r.subj)
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, true
}

func (e env) mustGet(t *testing.T, id uuid.UUID) row {
	t.Helper()
	r, ok := e.get(t, id)
	if !ok {
		t.Fatalf("message %s does not exist", id)
	}
	return r
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// job is a synthetic River job: attempt number attempt, started at at, with
// one recorded error per earlier attempt.
func job(id uuid.UUID, attempt int, at time.Time) *river.Job[email.SendArgs] {
	return &river.Job[email.SendArgs]{
		JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 5, AttemptedAt: &at, Errors: make([]rivertype.AttemptError, attempt-1)},
		Args:   email.SendArgs{MessageID: id},
	}
}

func TestArgsAndSchedule(t *testing.T) {
	args := email.SendArgs{MessageID: uuid.New()}
	if args.Kind() != email.KindSend || email.KindSend != "email_send" {
		t.Fatalf("Kind = %q", args.Kind())
	}
	if o := args.InsertOpts(); o.Queue != email.QueueEmail || email.QueueEmail != "email" || o.MaxAttempts != 5 {
		t.Fatalf("InsertOpts = %+v", o)
	}
	want := []time.Duration{time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour}
	if len(email.DefaultDelays) != len(want) {
		t.Fatalf("DefaultDelays = %v", email.DefaultDelays)
	}
	w := &email.Worker{}
	for i, d := range want {
		if email.DefaultDelays[i] != d {
			t.Fatalf("DefaultDelays = %v", email.DefaultDelays)
		}
		if got := w.NextRetry(job(args.MessageID, i+1, start)); !got.Equal(start.Add(d)) {
			t.Fatalf("after %d failures: %v, want %v", i+1, got, start.Add(d))
		}
	}
	if got := w.Timeout(job(args.MessageID, 1, start)); got != 45*time.Second {
		t.Fatalf("Timeout = %v", got)
	}
}

func TestRegister(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	for _, work := range []bool{true, false} {
		s := jobs.New()
		if err := email.Register(s, e.worker, work); err != nil {
			t.Fatalf("Register(work %v) = %v", work, err)
		}
		if c, err := s.Client(e.pool, true); err != nil || c == nil {
			t.Fatalf("Client(work %v) = %v, %v", work, c, err)
		}
	}
}

func TestQueueDisabled(t *testing.T) {
	e := newEnv(t, nil)
	if e.svc.Enabled() {
		t.Fatal("Enabled with no sender")
	}
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		inv := uuid.New()
		ok, err := e.svc.Queue(ctx, tx, q.New(e.pool).WithTx(tx), email.Outgoing{
			Kind: mail.KindInvite, Message: message("ann@example.com"), InviteID: &inv,
		})
		if ok {
			t.Error("Queue = true with email off")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, e.pool, `SELECT count(*) FROM email_messages`); n != 0 {
		t.Fatalf("%d messages stored with email off", n)
	}
	if n := count(t, e.pool, `SELECT count(*) FROM river_job`); n != 0 {
		t.Fatalf("%d jobs queued with email off", n)
	}
}

func TestQueueInTransaction(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	if !e.svc.Enabled() {
		t.Fatal("not Enabled with a sender")
	}
	ctx := context.Background()
	rollback := errors.New("roll back")
	inv := e.invite(t)
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		ok, err := e.svc.Queue(ctx, tx, q.New(e.pool).WithTx(tx), email.Outgoing{
			Kind: mail.KindInvite, Message: message("ann@example.com"), InviteID: &inv,
		})
		if err != nil || !ok {
			t.Fatalf("Queue = %v, %v", ok, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if n := count(t, e.pool, `SELECT count(*) FROM email_messages`); n != 0 {
		t.Fatalf("%d messages left after rollback", n)
	}
	if n := count(t, e.pool, `SELECT count(*) FROM river_job`); n != 0 {
		t.Fatalf("%d jobs left after rollback", n)
	}

	// Committed: the row and its job exist together.
	id := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("ann@example.com"), InviteID: &inv})
	r := e.mustGet(t, id)
	if r.status != "pending" || r.attempts != 0 || r.recipient != "ann@example.com" || r.subj != "You are invited" {
		t.Fatalf("row = %+v", r)
	}
	if n := count(t, e.pool, `SELECT count(*) FROM river_job WHERE kind = 'email_send' AND queue = 'email'
		AND args ->> 'messageId' = $1`, id.String()); n != 1 {
		t.Fatalf("%d jobs for the message, want 1", n)
	}
	if strings.Contains(e.logs.String(), "ann@") {
		t.Fatalf("queue log names the recipient:\n%s", e.logs.String())
	}
}

func TestQueueRejectsMismatchedLink(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	ctx := context.Background()
	inv, reset := e.invite(t), e.reset(t)
	for name, o := range map[string]email.Outgoing{
		"test kind":                {Kind: mail.KindTest},
		"unknown kind":             {Kind: "digest", InviteID: &inv},
		"invite without link":      {Kind: mail.KindInvite},
		"invite with reset":        {Kind: mail.KindInvite, PasswordResetID: &reset},
		"invite with both":         {Kind: mail.KindInvite, InviteID: &inv, PasswordResetID: &reset},
		"reset without link":       {Kind: mail.KindPasswordReset},
		"reset with invite":        {Kind: mail.KindPasswordReset, InviteID: &inv},
		"reset with both":          {Kind: mail.KindPasswordReset, InviteID: &inv, PasswordResetID: &reset},
		"notification with invite": {Kind: mail.KindNotification, InviteID: &inv},
		"notification with reset":  {Kind: mail.KindNotification, PasswordResetID: &reset},
		"security with invite":     {Kind: mail.KindSecurity, InviteID: &inv},
		"security with reset":      {Kind: mail.KindSecurity, PasswordResetID: &reset},
	} {
		o.Message = message("ann@example.com")
		err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			_, err := e.svc.Queue(ctx, tx, q.New(e.pool).WithTx(tx), o)
			return err
		})
		// Queue refuses it itself, before the table's check would.
		if pgErr := (*pgconn.PgError)(nil); err == nil || errors.As(err, &pgErr) {
			t.Errorf("%s: Queue = %v, want its own error", name, err)
		}
	}
	if n := count(t, e.pool, `SELECT count(*) FROM email_messages`); n != 0 {
		t.Fatalf("%d mismatched messages stored", n)
	}
	// The table refuses them too.
	for name, c := range map[string]struct {
		kind          string
		invite, reset *uuid.UUID
	}{
		"invite without link": {"invite", nil, nil},
		"invite with reset":   {"invite", &inv, &reset},
		"reset with invite":   {"password_reset", &inv, nil},
		"reset with both":     {"password_reset", &inv, &reset},
	} {
		_, err := e.pool.Exec(ctx, `INSERT INTO email_messages (kind, recipient, subject, invite_id, password_reset_id,
			status, created_at) VALUES ($1, 'a@example.com', 'S', $2, $3, 'pending', now())`, c.kind, c.invite, c.reset)
		if err == nil || !strings.Contains(err.Error(), "check constraint") {
			t.Errorf("%s: insert = %v, want a check violation", name, err)
		}
	}
}

func TestQueueNotificationEmail(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	m := message("ann@example.com")
	id := e.queue(t, email.Outgoing{Kind: mail.KindNotification, Message: m})
	if n := count(t, e.pool, `SELECT count(*) FROM email_messages WHERE id = $1 AND kind = 'notification'
		AND invite_id IS NULL AND password_reset_id IS NULL`, id); n != 1 {
		t.Fatalf("%d notification rows, want 1", n)
	}
	// A notification points to no link: it is always live and goes out.
	live, err := q.New(e.pool).GetEmailForSend(context.Background(), q.GetEmailForSendParams{ID: id, Now: e.clock.now()})
	if err != nil || !live.Live {
		t.Fatalf("GetEmailForSend = %+v, %v; want live", live, err)
	}
	if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if r := e.mustGet(t, id); r.status != "sent" {
		t.Fatalf("row = %+v", r)
	}
	if len(e.sender.sent) != 1 || e.sender.sent[0] != m {
		t.Fatalf("sent = %+v, want %+v", e.sender.sent, m)
	}
}

// A security email has no link either and is sent even to a person disabled
// meanwhile: it tells what happened to their account.
func TestQueueSecurityEmail(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	m := message("ann@example.com")
	e.exec(t, `UPDATE users SET email = 'ann@example.com', disabled = true WHERE id = $1`, e.owner)
	id := e.queue(t, email.Outgoing{Kind: mail.KindSecurity, Message: m})
	if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if r := e.mustGet(t, id); r.status != "sent" {
		t.Fatalf("row = %+v", r)
	}
	if len(e.sender.sent) != 1 || e.sender.sent[0] != m {
		t.Fatalf("sent = %+v, want %+v", e.sender.sent, m)
	}
}

// TestWorkerCancelsNotificationToDisabledUser: a notification email that
// was queued for a person disabled afterwards, and missed the cancel of the
// disable, is not sent.
func TestWorkerCancelsNotificationToDisabledUser(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	ctx := context.Background()
	var addr string
	if err := e.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, e.owner).Scan(&addr); err != nil {
		t.Fatal(err)
	}
	id := e.queue(t, email.Outgoing{Kind: mail.KindNotification, Message: message(strings.ToUpper(addr))})
	e.exec(t, `UPDATE users SET disabled = true WHERE id = $1`, e.owner)
	if err := e.worker.Work(ctx, job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if r := e.mustGet(t, id); r.status != "canceled" || r.bodyText != nil || r.finishedAt == nil {
		t.Fatalf("row = %+v, want canceled", r)
	}
	if e.sender.calls() != 0 {
		t.Fatal("sender called for a disabled person")
	}
	if logs := e.logs.String(); !strings.Contains(logs, "email canceled") || !strings.Contains(logs, "recipient disabled") {
		t.Fatalf("logs:\n%s", logs)
	}

	// Enabled again, a new notification email goes out.
	e.exec(t, `UPDATE users SET disabled = false WHERE id = $1`, e.owner)
	id = e.queue(t, email.Outgoing{Kind: mail.KindNotification, Message: message(addr)})
	if err := e.worker.Work(ctx, job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if r := e.mustGet(t, id); r.status != "sent" {
		t.Fatalf("row = %+v, want sent", r)
	}
}

func TestWorkerSends(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	inv := e.invite(t)
	m := message("ann@example.com")
	id := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: m, InviteID: &inv})
	if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	r := e.mustGet(t, id)
	if r.status != "sent" || r.attempts != 1 || r.bodyText != nil || r.bodyHTML != nil || r.lastError != nil ||
		r.finishedAt == nil || r.lastAttemptAt == nil || r.nextAttemptAt != nil {
		t.Fatalf("row = %+v", r)
	}
	if len(e.sender.sent) != 1 || e.sender.sent[0] != m {
		t.Fatalf("sent = %+v, want %+v", e.sender.sent, m)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "email sent") || strings.Contains(logs, "ann@") {
		t.Fatalf("logs:\n%s", logs)
	}
	// A finished message ends a repeated job quietly.
	if err := e.worker.Work(context.Background(), job(id, 2, start)); err != nil || e.sender.calls() != 1 {
		t.Fatalf("Work again = %v, %d sends", err, e.sender.calls())
	}
}

func TestWorkerSentWhileCanceled(t *testing.T) {
	sender := &fakeSender{}
	e := newEnv(t, sender)
	inv := e.invite(t)
	id := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("ann@example.com"), InviteID: &inv})
	sender.during = func() {
		e.exec(t, `UPDATE email_messages SET status = 'canceled', body_text = NULL, body_html = NULL,
			finished_at = now() WHERE id = $1`, id)
	}
	if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if r := e.mustGet(t, id); r.status != "canceled" {
		t.Fatalf("row = %+v", r)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "email sent") || !strings.Contains(logs, "canceled_meanwhile=true") {
		t.Fatalf("logs:\n%s", logs)
	}
}

func TestWorkerRetries(t *testing.T) {
	reply := &textproto.Error{Code: 550, Msg: "5.1.1 <ann@example.com>: Recipient address rejected"}
	sendErr := errors.New("connection refused")
	sender := &fakeSender{errs: []error{reply, sendErr, sendErr, sendErr, sendErr}}
	e := newEnv(t, sender)
	inv := e.invite(t)
	id := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("ann@example.com"), InviteID: &inv})
	ctx := context.Background()

	at := start.Add(5 * time.Second)
	err := e.worker.Work(ctx, job(id, 1, at))
	if err == nil {
		t.Fatal("a failed attempt returned nil")
	}
	if strings.Contains(err.Error(), "ann@") {
		t.Errorf("job error names the recipient: %v", err)
	}
	r := e.mustGet(t, id)
	if r.status != "retrying" || r.attempts != 1 || r.lastError == nil || *r.lastError != mail.SafeError(reply) ||
		r.nextAttemptAt == nil || !r.nextAttemptAt.Equal(at.Add(time.Minute)) || r.bodyText == nil || r.finishedAt != nil {
		t.Fatalf("row after the first failure = %+v", r)
	}
	// The full reply stays for admins; the log has only the domain.
	if !strings.Contains(*r.lastError, "ann@example.com") {
		t.Errorf("last_error = %q", *r.lastError)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "email failed") || strings.Contains(logs, "ann@") ||
		!strings.Contains(logs, "@example.com") {
		t.Fatalf("logs:\n%s", logs)
	}

	for attempt := 2; attempt <= 4; attempt++ {
		if err := e.worker.Work(ctx, job(id, attempt, at)); err == nil {
			t.Fatalf("attempt %d returned nil", attempt)
		}
	}
	r = e.mustGet(t, id)
	if r.status != "retrying" || r.attempts != 4 || !r.nextAttemptAt.Equal(at.Add(6*time.Hour)) {
		t.Fatalf("row after four failures = %+v", r)
	}
	if err := e.worker.Work(ctx, job(id, 5, at)); err == nil {
		t.Fatal("the last attempt returned nil")
	}
	r = e.mustGet(t, id)
	if r.status != "failed" || r.attempts != 5 || r.bodyText != nil || r.bodyHTML != nil || r.nextAttemptAt != nil ||
		r.finishedAt == nil || r.lastError == nil || *r.lastError != mail.SafeError(sendErr) {
		t.Fatalf("row after the last failure = %+v", r)
	}
}

func TestWorkerCancelsStaleInvite(t *testing.T) {
	for name, spoil := range map[string]func(e env, inv uuid.UUID){
		"revoked": func(e env, inv uuid.UUID) { e.exec(t, `UPDATE invites SET revoked_at = now() WHERE id = $1`, inv) },
		"used": func(e env, inv uuid.UUID) {
			e.exec(t, `UPDATE invites SET used_at = now(), used_by = created_by WHERE id = $1`, inv)
		},
		"expired": func(e env, _ uuid.UUID) { e.clock.set(start.Add(7*24*time.Hour + time.Second)) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, &fakeSender{})
			inv := e.invite(t)
			id := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("ann@example.com"), InviteID: &inv})
			spoil(e, inv)
			if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
				t.Fatalf("Work: %v", err)
			}
			r := e.mustGet(t, id)
			if r.status != "canceled" || r.bodyText != nil || r.bodyHTML != nil || r.finishedAt == nil {
				t.Fatalf("row = %+v", r)
			}
			if e.sender.calls() != 0 {
				t.Fatal("sender called for a stale invite")
			}
			if logs := e.logs.String(); !strings.Contains(logs, "email canceled") {
				t.Fatalf("logs:\n%s", logs)
			}
		})
	}
}

func TestWorkerCancelsExpiredReset(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	reset := e.reset(t)
	id := e.queue(t, email.Outgoing{Kind: mail.KindPasswordReset, Message: message("owner@example.com"), PasswordResetID: &reset})
	e.clock.set(start.Add(time.Hour))
	if err := e.worker.Work(context.Background(), job(id, 3, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	r := e.mustGet(t, id)
	if r.status != "canceled" || r.bodyText != nil || r.bodyHTML != nil {
		t.Fatalf("row = %+v", r)
	}
	if e.sender.calls() != 0 {
		t.Fatal("sender called for an expired reset")
	}
}

func TestWorkerCancelsUsedReset(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	reset := e.reset(t)
	id := e.queue(t, email.Outgoing{Kind: mail.KindPasswordReset, Message: message("owner@example.com"), PasswordResetID: &reset})
	e.exec(t, `UPDATE password_resets SET used_at = $2 WHERE id = $1`, reset, start)
	if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if r := e.mustGet(t, id); r.status != "canceled" || r.bodyText != nil || r.bodyHTML != nil {
		t.Fatalf("row = %+v", r)
	}
	if e.sender.calls() != 0 {
		t.Fatal("sender called for a used reset")
	}
}

func TestSupersededResetDeletesItsEmail(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	reset := e.reset(t)
	id := e.queue(t, email.Outgoing{Kind: mail.KindPasswordReset, Message: message("owner@example.com"), PasswordResetID: &reset})
	e.exec(t, `DELETE FROM password_resets WHERE id = $1`, reset)
	if _, ok := e.get(t, id); ok {
		t.Fatal("message outlived its password reset")
	}
	if err := e.worker.Work(context.Background(), job(id, 1, start)); err != nil {
		t.Fatalf("Work on a deleted message = %v, want nil", err)
	}
	if e.sender.calls() != 0 {
		t.Fatal("sender called for a deleted message")
	}
}

func TestCleanup(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	ctx := context.Background()
	old := start.Add(-31 * 24 * time.Hour)
	finish := func(id uuid.UUID, at time.Time) {
		e.exec(t, `UPDATE email_messages SET status = 'sent', body_text = NULL, body_html = NULL, finished_at = $2
			WHERE id = $1`, id, at)
	}

	revoked := e.invite(t)
	oldDone := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("a@example.com"), InviteID: &revoked})
	finish(oldDone, old)
	e.exec(t, `UPDATE invites SET revoked_at = now() WHERE id = $1`, revoked)

	active := e.invite(t)
	oldActive := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("b@example.com"), InviteID: &active})
	finish(oldActive, old)

	recentInv := e.invite(t)
	recent := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("c@example.com"), InviteID: &recentInv})
	finish(recent, start.Add(-10*24*time.Hour))
	e.exec(t, `UPDATE invites SET revoked_at = now() WHERE id = $1`, recentInv)

	orphanInv := e.invite(t)
	orphan := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("d@example.com"), InviteID: &orphanInv})
	e.exec(t, `DELETE FROM river_job WHERE args ->> 'messageId' = $1`, orphan.String())

	discardedInv := e.invite(t)
	discarded := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("f@example.com"), InviteID: &discardedInv})
	e.exec(t, `UPDATE river_job SET state = 'discarded', finalized_at = now() WHERE args ->> 'messageId' = $1`, discarded.String())

	liveInv := e.invite(t)
	live := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("e@example.com"), InviteID: &liveInv})

	n, err := e.svc.Cleanup(ctx, e.clock.now())
	if err != nil || n != 1 {
		t.Fatalf("Cleanup = %d, %v; want 1", n, err)
	}
	if _, ok := e.get(t, oldDone); ok {
		t.Error("an old finished message was kept")
	}
	for _, id := range []uuid.UUID{oldActive, recent} {
		if _, ok := e.get(t, id); !ok {
			t.Errorf("message %s was deleted", id)
		}
	}

	n, err = e.svc.RecoverInterrupted(ctx)
	if err != nil || n != 2 {
		t.Fatalf("RecoverInterrupted = %d, %v; want 2", n, err)
	}
	for name, id := range map[string]uuid.UUID{"job gone": orphan, "job discarded": discarded} {
		r := e.mustGet(t, id)
		if r.status != "failed" || r.lastError == nil || *r.lastError != "sending was interrupted" ||
			r.bodyText != nil || r.bodyHTML != nil || r.finishedAt == nil {
			t.Fatalf("%s: row = %+v", name, r)
		}
	}
	if r := e.mustGet(t, live); r.status != "pending" || r.bodyText == nil {
		t.Fatalf("row with a live job = %+v", r)
	}
}

// With email off at start, waiting messages are failed so they do not show as
// sending forever. If email is turned on later, their old jobs find them
// finished and end without sending.
func TestFailUnsendable(t *testing.T) {
	e := newEnv(t, &fakeSender{})
	ctx := context.Background()
	inv, retryInv, sentInv := e.invite(t), e.invite(t), e.invite(t)
	pending := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("a@example.com"), InviteID: &inv})
	retrying := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("b@example.com"), InviteID: &retryInv})
	e.exec(t, `UPDATE email_messages SET status = 'retrying', attempts = 1, next_attempt_at = $2 WHERE id = $1`,
		retrying, start.Add(time.Minute))
	sent := e.queue(t, email.Outgoing{Kind: mail.KindInvite, Message: message("c@example.com"), InviteID: &sentInv})
	e.exec(t, `UPDATE email_messages SET status = 'sent', body_text = NULL, body_html = NULL, finished_at = $2
		WHERE id = $1`, sent, start.Add(-time.Hour))
	reset := e.reset(t)
	resetMsg := e.queue(t, email.Outgoing{Kind: mail.KindPasswordReset, Message: message("d@example.com"), PasswordResetID: &reset})

	e.clock.set(start.Add(5 * time.Minute))
	n, err := e.svc.FailUnsendable(ctx, "email is not configured")
	if err != nil || n != 3 {
		t.Fatalf("FailUnsendable = %d, %v; want 3", n, err)
	}
	for _, id := range []uuid.UUID{pending, retrying, resetMsg} {
		r := e.mustGet(t, id)
		if r.status != "failed" || r.lastError == nil || *r.lastError != "email is not configured" ||
			r.bodyText != nil || r.bodyHTML != nil || r.nextAttemptAt != nil ||
			r.finishedAt == nil || !r.finishedAt.Equal(start.Add(5*time.Minute)) {
			t.Fatalf("row %s = %+v", id, r)
		}
	}
	if r := e.mustGet(t, sent); r.status != "sent" || r.lastError != nil || !r.finishedAt.Equal(start.Add(-time.Hour)) {
		t.Fatalf("sent row changed: %+v", r)
	}
	if n, err := e.svc.FailUnsendable(ctx, "email is not configured"); err != nil || n != 0 {
		t.Fatalf("FailUnsendable again = %d, %v; want 0", n, err)
	}

	// Email on again: the old jobs end quietly and the rows stay failed.
	for i, id := range []uuid.UUID{pending, retrying, resetMsg} {
		if err := e.worker.Work(ctx, job(id, i+1, e.clock.now())); err != nil {
			t.Fatalf("Work on a failed message = %v, want nil", err)
		}
		if r := e.mustGet(t, id); r.status != "failed" || r.attempts > 1 {
			t.Fatalf("row %s after an old job = %+v", id, r)
		}
	}
	if e.sender.calls() != 0 {
		t.Fatalf("%d sends for failed messages, want 0", e.sender.calls())
	}
}

func TestRedactAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"":                   "",
		"connection refused": "connection refused",
		"550 5.1.1 <ann.lee+x@example.com>: Recipient address rejected": "550 5.1.1 <@example.com>: Recipient address rejected",
		"from a@b.org to c_d@e.example":                                 "from @b.org to @e.example",
		"user name@host":                                                "user @host",
		"ünï@пример.рф":                                                 "@пример.рф",
		"ne\u0301e@example.com":                                         "@example.com",
		`550 <"ann lee"@example.com> no`:                                "550 <@example.com> no",
		`said "hi" to bob@x.org`:                                        `said "hi" to @x.org`,
	} {
		if got := email.RedactAddresses(in); got != want {
			t.Errorf("RedactAddresses(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEmailSettingsLocalBaseURL(t *testing.T) {
	smtp := config.SMTP{
		Host: "smtp.example.com", Port: 465, TLS: config.SMTPImplicitTLS,
		Username: "yalkos@example.com", Password: "s3cret-smtp-pass", From: "Yalkos <yalkos@example.com>",
	}
	for base, local := range map[string]bool{
		"http://localhost:8080": true, "http://127.0.0.1:8080": true, "https://yalkos.example.com": false,
	} {
		svc := email.New(nil, email.Options{Sender: &fakeSender{}, SMTP: smtp, BaseURL: base})
		got := svc.Settings()
		want := email.Settings{
			Enabled: true, Host: "smtp.example.com", Port: 465, TLS: "tls", UsernameSet: true,
			From: "Yalkos <yalkos@example.com>", BaseURL: base, BaseURLLocal: local,
		}
		if got != want {
			t.Errorf("%s: Settings() = %+v, want %+v", base, got, want)
		}
		if s := fmt.Sprintf("%+v", got); strings.Contains(s, smtp.Password) {
			t.Errorf("Settings() shows the password: %s", s)
		}
	}

	// Email off: only the base URL is known.
	got := email.New(nil, email.Options{BaseURL: "http://localhost:8080/"}).Settings()
	if want := (email.Settings{BaseURL: "http://localhost:8080", BaseURLLocal: true}); got != want {
		t.Errorf("off: Settings() = %+v, want %+v", got, want)
	}
}

func TestIsLocalHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LocalHost": true, "app.localhost": true, "127.0.0.1": true, "127.1.2.3": true,
		"::1": true, "0.0.0.0": true, "::": true, "tracker.example.com": false, "192.168.50.10": false, "10.0.0.1": false, "": false,
	} {
		if got := email.IsLocalHost(host); got != want {
			t.Errorf("isLocalHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestSendTest(t *testing.T) {
	ctx := context.Background()
	sender := &fakeSender{}
	logs := &bytes.Buffer{}
	svc := email.New(nil, email.Options{
		Sender: sender, BaseURL: "https://yalkos.example.com", Now: func() time.Time { return start },
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err := svc.SendTest(ctx, "olga@example.com", "Olga"); err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	want, err := mail.Render(mail.KindTest, "en", "olga@example.com", mail.TestData{
		SentBy: "Olga", BaseURL: "https://yalkos.example.com", SentAt: start,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sender.sent) != 1 || sender.sent[0] != want {
		t.Fatalf("sent %+v, want the test email %+v", sender.sent, want)
	}

	// A failure comes back as the safe text of the sender's error.
	sendErr := &textproto.Error{Code: 535, Msg: "5.7.8 Authentication failed\nfor olga@example.com"}
	wrapped := fmt.Errorf("smtp auth: %w", sendErr)
	sender.errs = []error{wrapped}
	err = svc.SendTest(ctx, "olga@example.com", "Olga")
	if want := mail.SafeError(wrapped); err == nil || err.Error() != want {
		t.Fatalf("SendTest error = %v, want %q", err, want)
	}
	var se *email.SendError
	if !errors.As(err, &se) {
		t.Errorf("SendTest error %T is not a *SendError", err)
	}
	if strings.Contains(logs.String(), "olga@") || !strings.Contains(logs.String(), "example.com") {
		t.Errorf("logs name more or less than the recipient's domain:\n%s", logs)
	}

	// Each user may send five test emails in ten minutes.
	user, other := uuid.New(), uuid.New()
	for i := range 5 {
		if err := svc.SendTestAs(ctx, user, "olga@example.com", "Olga"); err != nil {
			t.Fatalf("SendTestAs %d: %v", i+1, err)
		}
	}
	if err := svc.SendTestAs(ctx, user, "olga@example.com", "Olga"); !errors.Is(err, email.ErrRateLimited) {
		t.Fatalf("6th SendTestAs: %v, want ErrRateLimited", err)
	}
	if err := svc.SendTestAs(ctx, other, "ann@example.com", "Ann"); err != nil {
		t.Fatalf("another user: %v", err)
	}

	// Email off.
	off := email.New(nil, email.Options{BaseURL: "https://yalkos.example.com"})
	if err := off.SendTestAs(ctx, user, "olga@example.com", "Olga"); !errors.Is(err, email.ErrOff) {
		t.Fatalf("SendTestAs with email off: %v, want ErrOff", err)
	}
}

// blockingSender hangs like an SMTP server that never answers, until the
// send is canceled.
type blockingSender struct{}

func (blockingSender) Send(ctx context.Context, _ mail.Message) error {
	<-ctx.Done()
	return fmt.Errorf("smtp dial: %w", ctx.Err())
}

// A hung server gives its error within the test email's own bound, well
// before the browser gives up on the request.
func TestSendTestHungServer(t *testing.T) {
	svc := email.New(nil, email.Options{Sender: blockingSender{}, BaseURL: "https://yalkos.example.com"})
	email.SetTestTimeout(svc, 50*time.Millisecond)
	began := time.Now()
	err := svc.SendTest(context.Background(), "olga@example.com", "Olga")
	var se *email.SendError
	if !errors.As(err, &se) || se.Text != "smtp dial: context deadline exceeded" {
		t.Fatalf("SendTest error = %#v, want a *SendError with the timeout", err)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("SendTest took %v", d)
	}
}

func TestTestSendTimeout(t *testing.T) {
	// The browser gives up after 30 s; the test email must answer before that.
	if got := email.TestSendTimeout; got != 20*time.Second {
		t.Errorf("testSendTimeout = %v, want 20s", got)
	}
}
