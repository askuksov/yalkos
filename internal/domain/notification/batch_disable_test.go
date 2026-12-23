package notification_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/store/q"
)

// holdMailer calls during once, in the batch's transaction, before it queues
// the first email.
type holdMailer struct {
	notification.Mailer
	once   sync.Once
	during func()
}

func (m *holdMailer) Queue(ctx context.Context, tx pgx.Tx, db *q.Queries, o email.Outgoing) (bool, error) {
	m.once.Do(m.during)
	return m.Mailer.Queue(ctx, tx, db, o)
}

// TestDisableWaitsForTheBatch: a person disabled while their batch writes the
// email waits for the batch, and the cancel of their waiting emails then
// takes that email too.
func TestDisableWaitsForTheBatch(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	inserter, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	mailer := email.New(e.pool, email.Options{Sender: fakeMail{}, BaseURL: batchBase, Now: e.clk.now})
	mailer.SetQueue(inserter)
	accounts := account.New(e.pool, time.Now, batchBase)
	done := make(chan error, 1)
	waited := false
	e.batch.SetEmail(&holdMailer{Mailer: mailer, during: func() {
		go func() { done <- accounts.SetMemberDisabled(ctx, e.c, e.b.ID, true) }()
		select {
		case err := <-done:
			done <- err
		case <-time.After(300 * time.Millisecond):
			waited = true
		}
	}})

	is := e.create(ctx, t, e.a, issue.CreateInput{Title: "Notify people"})
	e.add(t, e.b, is.ID, notification.KindAssigned, nil)
	e.later(notification.QuietWindow)
	if d := e.run(t, e.b); d != 0 {
		t.Fatalf("snoozed %v, want done", d)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("disable: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the disable did not finish")
	}
	if !waited {
		t.Error("the disable did not wait for the batch")
	}
	var status string
	if err := e.pool.QueryRow(ctx, `SELECT status FROM email_messages WHERE kind = 'notification'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "canceled" {
		t.Errorf("the email to the disabled person is %s, want canceled", status)
	}
}
