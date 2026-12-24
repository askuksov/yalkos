package notification_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/jobs"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/notify"
	chn "github.com/askuksov/yalkos/internal/notify/channel"
)

const batchBase = "https://yalkos.example.com"

// batchStart is well after the times the emitter's own clock gives, so that
// notifications made through the services are old for the batch clock.
var batchStart = time.Date(2026, 1, 1, 6, 0, 0, 0, time.UTC)

// testClock is a settable time source.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// fakeMail is an SMTP sender that is never asked to send: the tests read the
// stored messages.
type fakeMail struct{}

func (fakeMail) Send(context.Context, mail.Message) error { return nil }

// fakeChannels records the digests it is given and returns scripted errors,
// one per call, then nil.
type fakeChannels struct {
	mu    sync.Mutex
	sent  []notify.Digest
	kinds []chn.Kind
	errs  []error
}

func (f *fakeChannels) Send(_ context.Context, k chn.Kind, _ chn.Config, d notify.Digest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, d)
	f.kinds = append(f.kinds, k)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return nil
}

// batchEnv is an env whose notifications go to a batch service on a
// settable clock. River is not started: run works the user's batch job the
// way River would.
type batchEnv struct {
	env
	clk      *testClock
	batch    *notification.Service
	worker   *notification.BatchWorker
	channels *fakeChannels
	logs     *logBuffer
}

func newBatchEnv(t *testing.T, smtp bool) batchEnv {
	t.Helper()
	return newBatchEnvAt(t, smtp, batchBase)
}

// newBatchEnvAt is newBatchEnv with the batches' public address base.
func newBatchEnvAt(t *testing.T, smtp bool, base string) batchEnv {
	t.Helper()
	e := newEnv(t, notification.Options{EmailEnabled: func() bool { return smtp }})
	clk := &testClock{t: batchStart}
	inserter, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var sender mail.Sender
	if smtp {
		sender = fakeMail{}
	}
	mailer := email.New(e.pool, email.Options{Sender: sender, BaseURL: batchBase, Now: clk.now})
	mailer.SetQueue(inserter)
	ch := &fakeChannels{}
	logs := &logBuffer{}
	b := notification.New(e.pool, notification.Options{
		Now: clk.now, Channels: ch, BaseURL: base, Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	b.SetQueue(inserter)
	b.SetEmail(mailer)
	// River completes a job in a transaction only inside its own workers:
	// the tests do what it does.
	notification.SetCompleteJob(b, func(ctx context.Context, tx pgx.Tx, id int64) error {
		tag, err := tx.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE id = $1 AND state = 'running'`, id)
		if err == nil && tag.RowsAffected() != 1 {
			err = errors.New("job must be running")
		}
		return err
	})
	e.svc.SetBatch(b)
	return batchEnv{
		env: e, clk: clk, batch: b, worker: &notification.BatchWorker{Service: b}, channels: ch, logs: logs,
	}
}

func (b batchEnv) later(d time.Duration) { b.clk.set(b.clk.now().Add(d)) }

// add stores a notification for user at the batch clock's time and asks for
// a batch, as the emitter does for one that goes beyond the inbox.
func (b batchEnv) add(t *testing.T, user account.User, issueID uuid.UUID, kind notification.Kind, data map[string]string) {
	t.Helper()
	ctx := context.Background()
	raw, _ := json.Marshal(data)
	if data == nil {
		raw = []byte("{}")
	}
	err := pgx.BeginFunc(ctx, b.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO notifications (user_id, issue_id, kind, actor_id, via, data, created_at)
			VALUES ($1, $2, $3, $4, 'mcp', $5, $6)`, user.ID, issueID, string(kind), b.a.ID, raw, b.clk.now()); err != nil {
			return err
		}
		return b.batch.Schedule(ctx, tx, user.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type batchJob struct {
	id    int64
	state string
	at    time.Time
}

// liveJobs lists the user's batch jobs that River would still work.
func (b batchEnv) liveJobs(t *testing.T, user account.User) []batchJob {
	t.Helper()
	rows, err := b.pool.Query(context.Background(), `SELECT id, state::text, scheduled_at FROM river_job
		WHERE kind = 'notification_batch' AND args->>'userId' = $1
		  AND state IN ('available', 'pending', 'running', 'scheduled', 'retryable') ORDER BY id`, user.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (batchJob, error) {
		var j batchJob
		err := r.Scan(&j.id, &j.state, &j.at)
		return j, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

// due tells whether the user has a batch job due at the batch clock's time.
func (b batchEnv) due(t *testing.T, user account.User) bool {
	t.Helper()
	jobs := b.liveJobs(t, user)
	return len(jobs) == 1 && !jobs[0].at.After(b.clk.now())
}

// run works the user's one live batch job at the batch clock's time, as
// River would: running while Work runs, then scheduled again when it
// snoozes. A batch that ends completes its own job
// in its transaction. It returns the snooze, zero when the job completed.
func (b batchEnv) run(t *testing.T, user account.User) time.Duration {
	t.Helper()
	return b.runThen(t, user, nil)
}

// runThen is run that calls then, when set, after Work returns and before
// River would record the outcome.
func (b batchEnv) runThen(t *testing.T, user account.User, then func()) time.Duration {
	t.Helper()
	ctx := context.Background()
	jobs := b.liveJobs(t, user)
	if len(jobs) != 1 {
		t.Fatalf("%d live batch jobs for the user, want 1", len(jobs))
	}
	j := jobs[0]
	if j.at.After(b.clk.now()) {
		t.Fatalf("batch job due at %v, the clock is at %v", j.at, b.clk.now())
	}
	b.exec(t, `UPDATE river_job SET state = 'running', attempt = attempt + 1, attempted_at = now() WHERE id = $1`, j.id)
	err := b.worker.Work(ctx, &river.Job[notification.BatchArgs]{
		JobRow: &rivertype.JobRow{ID: j.id, Attempt: 1, MaxAttempts: 25, State: rivertype.JobStateRunning},
		Args:   notification.BatchArgs{UserID: user.ID},
	})
	if then != nil {
		then()
	}
	var snooze *rivertype.JobSnoozeError
	switch {
	case err == nil:
		var state string
		if err := b.pool.QueryRow(ctx, `SELECT state::text FROM river_job WHERE id = $1`, j.id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != "completed" {
			t.Fatalf("batch returned nil, its job is %s, want completed", state)
		}
		return 0
	case errors.As(err, &snooze):
		if snooze.Duration <= 0 {
			t.Fatalf("snoozed for %v", snooze.Duration)
		}
		b.exec(t, `UPDATE river_job SET state = 'scheduled', attempt = attempt - 1, scheduled_at = $2 WHERE id = $1`,
			j.id, b.clk.now().Add(snooze.Duration))
		return snooze.Duration
	}
	t.Fatalf("Work: %v", err)
	return 0
}

func (b batchEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := b.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

type sentEmail struct {
	to, subject, text, html string
}

func (b batchEnv) emails(t *testing.T) []sentEmail {
	t.Helper()
	rows, err := b.pool.Query(context.Background(), `SELECT recipient, subject, body_text, body_html FROM email_messages
		WHERE kind = 'notification' ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sentEmail, error) {
		var m sentEmail
		err := r.Scan(&m.to, &m.subject, &m.text, &m.html)
		return m, err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Each message has its send job.
	if n := b.countJobs(t, "email_send"); n != len(out) {
		t.Fatalf("%d email jobs for %d messages", n, len(out))
	}
	return out
}

func (b batchEnv) countJobs(t *testing.T, kind string) int {
	t.Helper()
	var n int
	if err := b.pool.QueryRow(context.Background(), `SELECT count(*) FROM river_job WHERE kind = $1`, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

type channelJob struct {
	args        notification.ChannelArgs
	queue       string
	maxAttempts int
}

func (b batchEnv) channelJobs(t *testing.T) []channelJob {
	t.Helper()
	rows, err := b.pool.Query(context.Background(), `SELECT args, queue, max_attempts FROM river_job
		WHERE kind = 'notification_channel' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (channelJob, error) {
		var raw []byte
		var j channelJob
		if err := r.Scan(&raw, &j.queue, &j.maxAttempts); err != nil {
			return j, err
		}
		return j, json.Unmarshal(raw, &j.args)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (b batchEnv) undispatched(t *testing.T, user account.User) int {
	t.Helper()
	var n int
	if err := b.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications
		WHERE user_id = $1 AND dispatched_at IS NULL`, user.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// discordChannel adds a Discord channel for user straight to the table.
func (b batchEnv) discordChannel(t *testing.T, user account.User) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := b.pool.QueryRow(context.Background(), `INSERT INTO notification_channels (user_id, kind, name, config, created_at, updated_at)
		VALUES ($1, 'discord', 'Discord', '{"url":"https://discord.example/api/webhooks/1/secret"}', now(), now()) RETURNING id`,
		user.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBatchArgs(t *testing.T) {
	b := notification.BatchArgs{UserID: uuid.New()}
	if b.Kind() != "notification_batch" || notification.QueueNotifications != "notifications" {
		t.Fatalf("Kind = %q, queue %q", b.Kind(), notification.QueueNotifications)
	}
	o := b.InsertOpts()
	if o.Queue != notification.QueueNotifications || !o.UniqueOpts.ByArgs {
		t.Fatalf("batch InsertOpts = %+v", o)
	}
	for _, s := range []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateScheduled, rivertype.JobStateRetryable} {
		found := false
		for _, got := range o.UniqueOpts.ByState {
			found = found || got == s
		}
		if !found {
			t.Errorf("batch is not unique while %s", s)
		}
	}
	c := notification.ChannelArgs{ChannelID: uuid.New()}
	if c.Kind() != "notification_channel" {
		t.Fatalf("Kind = %q", c.Kind())
	}
	if o := c.InsertOpts(); o.Queue != notification.QueueNotifications || o.MaxAttempts != 5 {
		t.Fatalf("channel InsertOpts = %+v", o)
	}
}

func TestRegister(t *testing.T) {
	e := newBatchEnv(t, true)
	s := jobs.New()
	if err := notification.Register(s, e.worker, &notification.ChannelWorker{Service: e.batch}); err != nil {
		t.Fatalf("Register = %v", err)
	}
	if c, err := s.Client(e.pool, true); err != nil || c == nil {
		t.Fatalf("Client = %v, %v", c, err)
	}
}

func TestBatchWaitsForQuiet(t *testing.T) {
	e := newBatchEnv(t, true)
	is := e.create(context.Background(), t, e.a, issue.CreateInput{Title: "Notify people"})
	t0 := e.clk.now()
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	if jobs := e.liveJobs(t, e.b); len(jobs) != 1 || !jobs[0].at.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("batch jobs = %+v, want one at t0+2m", jobs)
	}
	e.later(time.Minute)
	e.add(t, e.b, is.ID, notification.KindMentioned, nil)
	if jobs := e.liveJobs(t, e.b); len(jobs) != 1 {
		t.Fatalf("batch jobs = %+v, want still one", jobs)
	}

	e.clk.set(t0.Add(2 * time.Minute))
	if d := e.run(t, e.b); d != time.Minute {
		t.Fatalf("at t0+2m snoozed %v, want 1m (to t0+3m)", d)
	}
	if got := e.emails(t); len(got) != 0 {
		t.Fatalf("emails before the quiet window = %+v", got)
	}
	e.clk.set(t0.Add(3 * time.Minute))
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("at t0+3m snoozed %v, want done", d)
	}
	got := e.emails(t)
	if len(got) != 1 {
		t.Fatalf("%d emails, want 1", len(got))
	}
	m := got[0]
	if m.to != e.b.Email || m.subject != "2 updates in "+is.Identifier {
		t.Errorf("email to %q, subject %q", m.to, m.subject)
	}
	for _, s := range []string{
		is.Identifier + " Notify people\n• " + e.a.Name + " via MCP assigned you\n• " + e.a.Name + " via MCP mentioned you\n" +
			batchBase + "/issue/" + is.Identifier + "\n",
		"Manage notifications: " + batchBase + "/settings/notifications",
	} {
		if !strings.Contains(m.text, s) {
			t.Errorf("email lacks %q:\n%s", s, m.text)
		}
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
	if jobs := e.liveJobs(t, e.b); len(jobs) != 0 {
		t.Errorf("batch jobs left: %+v", jobs)
	}
}

func TestBatchMaxWindow(t *testing.T) {
	e := newBatchEnv(t, true)
	is := e.create(context.Background(), t, e.a, issue.CreateInput{})
	t0 := e.clk.now()
	var first time.Time
	for m := 0; m < 15; m++ {
		e.clk.set(t0.Add(time.Duration(m) * time.Minute))
		e.add(t, e.b, is.ID, notification.KindMentioned, nil)
		if e.due(t, e.b) {
			e.run(t, e.b)
		}
		if first.IsZero() && len(e.emails(t)) > 0 {
			first = e.clk.now()
		}
	}
	if first.IsZero() || first.After(t0.Add(10*time.Minute)) {
		t.Fatalf("first email at %v, want by t0+10m (%v)", first, t0.Add(10*time.Minute))
	}
	if got := e.emails(t)[0]; got.subject != "11 updates in "+is.Identifier {
		t.Errorf("first email subject %q, want the 11 events up to t0+10m", got.subject)
	}
}

func TestBatchBulkChangeOneMessage(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	discord := e.discordChannel(t, e.b)
	e.pref(t, e.b, notification.CategoryStates, notification.TargetEmail, true)
	e.pref(t, e.b, notification.CategoryStates, notification.Target(discord.String()), true)
	progress := e.state(t, e.p.ID, "In Progress")
	for range 50 {
		is := e.create(ctx, t, e.a, issue.CreateInput{})
		e.follow(t, is.ID, true, e.b)
		if _, err := e.issues.Update(ctx, e.a, is.ID, issue.Patch{StateID: &progress.ID}); err != nil {
			t.Fatal(err)
		}
	}
	jobs := e.liveJobs(t, e.b)
	if len(jobs) != 1 {
		t.Fatalf("%d batch jobs for 50 changes, want 1", len(jobs))
	}
	e.clk.set(jobs[0].at)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v, want done", d)
	}

	mails := e.emails(t)
	if len(mails) != 1 || mails[0].to != e.b.Email {
		t.Fatalf("emails = %+v, want one for b", mails)
	}
	m := mails[0]
	if m.subject != "50 updates in 50 issues" {
		t.Errorf("subject %q", m.subject)
	}
	if n := strings.Count(m.text, "changed state Todo → In Progress"); n != 20 {
		t.Errorf("email lists %d issues, want 20:\n%s", n, m.text)
	}
	if !strings.Contains(m.text, "…and 30 more in your inbox") || !strings.Contains(m.text, batchBase+"/inbox") {
		t.Errorf("email does not count the rest:\n%s", m.text)
	}
	// The newest issue comes first.
	if !strings.HasPrefix(m.text, "YLK-50 ") {
		t.Errorf("email does not start with the newest issue:\n%s", m.text)
	}

	cj := e.channelJobs(t)
	if len(cj) != 1 {
		t.Fatalf("%d channel jobs, want 1", len(cj))
	}
	j := cj[0]
	if j.args.ChannelID != discord || j.queue != notification.QueueNotifications || j.maxAttempts != 5 {
		t.Errorf("channel job = %+v", j)
	}
	d := j.args.Digest
	if len(d.Issues) != 20 || d.More != 30 || d.InboxURL != batchBase+"/inbox" ||
		d.SettingsURL != batchBase+"/settings/notifications" || d.Recipient.ID != e.b.ID.String() {
		t.Errorf("digest: %d issues, More %d, inbox %q, settings %q, recipient %+v",
			len(d.Issues), d.More, d.InboxURL, d.SettingsURL, d.Recipient)
	}
	if got := notify.Subject(d); got != "50 updates in 50 issues" || d.TotalEvents != 50 || d.TotalIssues != 50 {
		t.Errorf("channel subject %q (totals %d/%d), want 50 updates in 50 issues", got, d.TotalEvents, d.TotalIssues)
	}
	if first := d.Issues[0]; first.Identifier != "YLK-50" || first.URL != batchBase+"/issue/YLK-50" ||
		len(first.Events) != 1 || first.Events[0].Kind != "state" || first.Events[0].From != "Todo" ||
		first.Events[0].To != "In Progress" || first.Events[0].Actor != e.a.Name {
		t.Errorf("first issue = %+v", first)
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
}

func TestBatchSkipsReadNotifications(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	discord := e.discordChannel(t, e.b)
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	if err := e.svc.MarkRead(ctx, e.b.ID, is.ID); err != nil {
		t.Fatal(err)
	}
	e.later(2 * time.Minute)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v", d)
	}
	if got := e.emails(t); len(got) != 0 {
		t.Errorf("emails = %+v, want none", got)
	}
	if got := e.channelJobs(t); len(got) != 0 {
		t.Errorf("channel jobs = %+v, want none for %v", got, discord)
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
}

func TestBatchSkipsDeletedIssuesAndDisabledUsers(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	gone := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, gone.ID, notification.KindAssigned, nil)
	e.exec(t, `UPDATE issues SET deleted_at = now() WHERE id = $1`, gone.ID)
	kept := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.d, kept.ID, notification.KindAssigned, nil)
	e.exec(t, `UPDATE users SET disabled = true WHERE id = $1`, e.d.ID)
	e.later(2 * time.Minute)
	e.run(t, e.b)
	e.run(t, e.d)
	if got := e.emails(t); len(got) != 0 {
		t.Errorf("emails = %+v, want none", got)
	}
	if e.undispatched(t, e.b)+e.undispatched(t, e.d) != 0 {
		t.Error("notifications left undispatched")
	}
}

func TestBatchPerTargetCategories(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	discord := e.discordChannel(t, e.b)
	e.pref(t, e.b, notification.CategoryComments, notification.Target(discord.String()), true)
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(time.Second)
	e.add(t, e.b, is.ID, notification.KindComment, map[string]string{"excerpt": "first comment"})
	e.later(2 * time.Minute)
	e.run(t, e.b)

	mails := e.emails(t)
	if len(mails) != 1 || strings.Contains(mails[0].text, "first comment") || !strings.Contains(mails[0].text, "assigned you") {
		t.Fatalf("emails = %+v, want one with the assignment only", mails)
	}
	cj := e.channelJobs(t)
	if len(cj) != 1 || len(cj[0].args.Digest.Issues) != 1 {
		t.Fatalf("channel jobs = %+v, want one", cj)
	}
	events := cj[0].args.Digest.Issues[0].Events
	if len(events) != 2 || events[0].Kind != "assigned" || events[1].Kind != "comment" || events[1].Excerpt != "first comment" ||
		events[1].Via != "mcp" {
		t.Errorf("Discord events = %+v, want the assignment then the comment", events)
	}

	// Only a comment: Discord gets it, no email is queued.
	e.later(time.Hour)
	e.add(t, e.b, is.ID, notification.KindComment, map[string]string{"excerpt": "second comment"})
	e.later(2 * time.Minute)
	e.run(t, e.b)
	if got := e.emails(t); len(got) != 1 {
		t.Errorf("%d emails, want still 1", len(got))
	}
	if got := e.channelJobs(t); len(got) != 2 {
		t.Errorf("%d channel jobs, want 2", len(got))
	}
}

func TestBatchNoEmailWhenSMTPOff(t *testing.T) {
	e := newBatchEnv(t, false)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(2 * time.Minute)
	e.run(t, e.b)
	if n := e.countJobs(t, "email_send"); n != 0 {
		t.Errorf("%d email jobs with SMTP off", n)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM email_messages`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d email messages with SMTP off (%v)", n, err)
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
}

func TestBatchEventDuringDispatchIsSentNext(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(2 * time.Minute)
	once := sync.Once{}
	notification.SetAfterLoad(e.batch, func() {
		once.Do(func() {
			// Committed while the batch is running: River skips the second
			// unique job.
			e.add(t, e.b, is.ID, notification.KindMentioned, nil)
		})
	})
	if d := e.run(t, e.b); d != 2*time.Minute {
		t.Fatalf("snoozed %v, want 2m for the late event", d)
	}
	if got := e.emails(t); len(got) != 1 || got[0].subject != is.Identifier+": "+e.a.Name+" via MCP assigned you" {
		t.Fatalf("emails = %+v, want the assignment", got)
	}
	if n := e.undispatched(t, e.b); n != 1 {
		t.Fatalf("%d undispatched, want the late one", n)
	}
	e.later(2 * time.Minute)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v, want done", d)
	}
	got := e.emails(t)
	if len(got) != 2 || got[1].subject != is.Identifier+": "+e.a.Name+" via MCP mentioned you" {
		t.Fatalf("emails = %+v, want the mention next", got)
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
}

func TestRecoverStrandedBatches(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	insert := func(u account.User, age time.Duration) {
		e.exec(t, `INSERT INTO notifications (user_id, issue_id, kind, data, created_at) VALUES ($1, $2, 'assigned', '{}', $3)`,
			u.ID, is.ID, e.clk.now().Add(-age))
	}
	insert(e.b, 20*time.Minute) // stranded: no job
	insert(e.c, 5*time.Minute)  // too young to tell
	e.later(-20 * time.Minute)
	e.add(t, e.d, is.ID, notification.KindAssigned, nil) // has its job
	e.later(20 * time.Minute)

	for range 2 {
		if err := e.batch.RecoverStrandedBatches(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if jobs := e.liveJobs(t, e.b); len(jobs) != 1 || jobs[0].at.After(e.clk.now()) {
		t.Errorf("b's batch jobs = %+v, want one due now", jobs)
	}
	if jobs := e.liveJobs(t, e.c); len(jobs) != 0 {
		t.Errorf("c's batch jobs = %+v, want none", jobs)
	}
	if jobs := e.liveJobs(t, e.d); len(jobs) != 1 {
		t.Errorf("d's batch jobs = %+v, want its own only", jobs)
	}
	// The recovered batch delivers.
	e.run(t, e.b)
	if got := e.emails(t); len(got) != 1 || got[0].to != e.b.Email {
		t.Errorf("emails = %+v, want b's", got)
	}
}

// channelRow reads the delivery status of a channel.
func (b batchEnv) channelStatus(t *testing.T, id uuid.UUID) (success, failure *time.Time, lastError *string) {
	t.Helper()
	if err := b.pool.QueryRow(context.Background(), `SELECT last_success_at, last_error_at, last_error
		FROM notification_channels WHERE id = $1`, id).Scan(&success, &failure, &lastError); err != nil {
		t.Fatal(err)
	}
	return success, failure, lastError
}

func channelJobOf(id uuid.UUID, attempt int) *river.Job[notification.ChannelArgs] {
	return &river.Job[notification.ChannelArgs]{
		JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: 5},
		Args: notification.ChannelArgs{ChannelID: id, Digest: notify.Digest{
			Issues: []notify.IssueDigest{{Identifier: "YLK-1", Events: []notify.Event{{Kind: "assigned", Actor: "Anna"}}}},
		}},
	}
}

func TestChannelJobPermanentErrorCancels(t *testing.T) {
	e := newBatchEnv(t, true)
	id := e.discordChannel(t, e.b)
	e.channels.errs = []error{&chn.Error{Status: 404, Text: "the receiver answered 404 Not Found", Permanent: true}}
	w := &notification.ChannelWorker{Service: e.batch}
	err := w.Work(context.Background(), channelJobOf(id, 1))
	var cancel *rivertype.JobCancelError
	if !errors.As(err, &cancel) {
		t.Fatalf("Work = %v, want the job canceled", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error shows the address: %v", err)
	}
	success, failure, last := e.channelStatus(t, id)
	if success != nil || failure == nil || last == nil || *last != "the receiver answered 404 Not Found" {
		t.Errorf("status = %v, %v, %v", success, failure, last)
	}
	if len(e.channels.kinds) != 1 || e.channels.kinds[0] != chn.KindDiscord || e.channels.sent[0].Issues[0].Identifier != "YLK-1" {
		t.Errorf("sent %v %+v", e.channels.kinds, e.channels.sent)
	}
}

func TestChannelJobRetriesAndRecordsError(t *testing.T) {
	e := newBatchEnv(t, true)
	id := e.discordChannel(t, e.b)
	e.channels.errs = []error{&chn.Error{Status: 503, Text: "the receiver answered 503 Service Unavailable"}}
	w := &notification.ChannelWorker{Service: e.batch}
	err := w.Work(context.Background(), channelJobOf(id, 1))
	var cancel *rivertype.JobCancelError
	var snooze *rivertype.JobSnoozeError
	if err == nil || errors.As(err, &cancel) || errors.As(err, &snooze) {
		t.Fatalf("Work = %v, want a plain error for River to retry", err)
	}
	success, failure, last := e.channelStatus(t, id)
	if success != nil || failure == nil || last == nil || *last != "the receiver answered 503 Service Unavailable" {
		t.Errorf("status = %v, %v, %v", success, failure, last)
	}
	// The retry goes through.
	e.later(time.Minute)
	if err := w.Work(context.Background(), channelJobOf(id, 2)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if success, _, _ := e.channelStatus(t, id); success == nil || !success.Equal(e.clk.now()) {
		t.Errorf("last success = %v, want %v", success, e.clk.now())
	}
	// A channel deleted meanwhile ends the job quietly.
	e.exec(t, `DELETE FROM notification_channels WHERE id = $1`, id)
	if err := w.Work(context.Background(), channelJobOf(id, 1)); err != nil {
		t.Fatalf("deleted channel: %v", err)
	}
	if len(e.channels.sent) != 2 {
		t.Errorf("%d sends, want 2", len(e.channels.sent))
	}
}

func TestBatchEventCommittedDuringFinalCheckIsSentNext(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(2 * time.Minute)
	var change pgx.Tx
	notification.SetAfterLoad(e.batch, func() {
		if change != nil {
			return
		}
		// A change asks for b's batch while it runs and commits only after
		// the batch has finished: River skips its unique job. (River's
		// insert also locks the running job's row until the change commits:
		// recording the outcome waits for it.)
		var err error
		if change, err = e.pool.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = change.Rollback(context.Background()) })
		if _, err := change.Exec(ctx, `INSERT INTO notifications (user_id, issue_id, kind, actor_id, via, data, created_at)
			VALUES ($1, $2, 'mentioned', $3, 'mcp', '{}', $4)`, e.b.ID, is.ID, e.a.ID, e.clk.now()); err != nil {
			t.Fatal(err)
		}
		if err := e.batch.Schedule(ctx, change, e.b.ID); err != nil {
			t.Fatal(err)
		}
	})
	d := e.runThen(t, e.b, func() {
		if change == nil {
			t.Fatal("the change did not run")
		}
		if err := change.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})
	if d != 2*time.Minute {
		t.Fatalf("snoozed %v, want 2m for the change still running", d)
	}
	if jobs := e.liveJobs(t, e.b); len(jobs) != 1 {
		t.Fatalf("batch jobs = %+v, want the snoozed one", jobs)
	}
	e.later(2 * time.Minute)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v, want done", d)
	}
	got := e.emails(t)
	if len(got) != 2 || got[1].subject != is.Identifier+": "+e.a.Name+" via MCP mentioned you" {
		t.Fatalf("emails = %+v, want the mention by the next run", got)
	}
}

func TestBatchDropsUnreadableNotification(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindComment, map[string]string{"excerpt": "secret words"})
	e.exec(t, `UPDATE notifications SET data = '{"excerpt": 5}' WHERE user_id = $1`, e.b.ID)
	e.later(time.Second)
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(2 * time.Minute)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v, want done", d)
	}
	got := e.emails(t)
	if len(got) != 1 || got[0].subject != is.Identifier+": "+e.a.Name+" via MCP assigned you" {
		t.Fatalf("emails = %+v, want the assignment alone", got)
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "notification skipped") || strings.Contains(logs, "secret") {
		t.Errorf("logs:\n%s", logs)
	}
}

func TestBatchEmailThatCannotRenderIsDropped(t *testing.T) {
	// Without a public address an email cannot be written; channels still get
	// their message.
	e := newBatchEnvAt(t, true, "")
	ctx := context.Background()
	discord := e.discordChannel(t, e.b)
	is := e.create(ctx, t, e.a, issue.CreateInput{})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(2 * time.Minute)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v, want done", d)
	}
	if got := e.emails(t); len(got) != 0 {
		t.Errorf("emails = %+v, want none", got)
	}
	if got := e.channelJobs(t); len(got) != 1 || got[0].args.ChannelID != discord {
		t.Errorf("channel jobs = %+v, want Discord's", got)
	}
	if n := e.undispatched(t, e.b); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "notification email skipped") {
		t.Errorf("logs:\n%s", logs)
	}
}

func TestChannelJobSentOnceWhenStatusFails(t *testing.T) {
	e := newBatchEnv(t, true)
	id := e.discordChannel(t, e.b)
	e.exec(t, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	e.exec(t, `CREATE TRIGGER refuse BEFORE UPDATE ON notification_channels FOR EACH ROW EXECUTE FUNCTION refuse()`)
	w := &notification.ChannelWorker{Service: e.batch}
	if err := w.Work(context.Background(), channelJobOf(id, 1)); err != nil {
		t.Fatalf("Work = %v, want nil once the message went out", err)
	}
	if len(e.channels.sent) != 1 {
		t.Errorf("%d sends, want 1", len(e.channels.sent))
	}
	if logs := e.logs.String(); !strings.Contains(logs, "channel status not recorded") || strings.Contains(logs, "secret") {
		t.Errorf("logs:\n%s", logs)
	}
}

func TestChannelJobOfDisabledOwnerEndsQuietly(t *testing.T) {
	e := newBatchEnv(t, true)
	id := e.discordChannel(t, e.b)
	e.exec(t, `UPDATE users SET disabled = true WHERE id = $1`, e.b.ID)
	w := &notification.ChannelWorker{Service: e.batch}
	if err := w.Work(context.Background(), channelJobOf(id, 1)); err != nil {
		t.Fatalf("Work = %v, want nil", err)
	}
	if len(e.channels.sent) != 0 {
		t.Errorf("%d sends to a disabled person's channel", len(e.channels.sent))
	}
}
