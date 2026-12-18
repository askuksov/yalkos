package attachment_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/live/livetest"
)

// liveEvents writes events as "kind action id issue" and checks that each
// names the project and the actor.
func liveEvents(t *testing.T, e env, got []live.Event, actor uuid.UUID) []string {
	t.Helper()
	out := make([]string, len(got))
	for n, ev := range got {
		issueID := "-"
		if ev.IssueID != nil {
			issueID = ev.IssueID.String()
		}
		out[n] = fmt.Sprintf("%s %s %s %s", ev.Kind, ev.Action, ev.ID, issueID)
		if !slices.Equal(ev.ProjectIDs, []uuid.UUID{e.ylk.ID}) || ev.ActorID == nil || *ev.ActorID != actor {
			t.Errorf("event %s: projects %v, actor %v", out[n], ev.ProjectIDs, ev.ActorID)
		}
	}
	return out
}

func wantLive(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

func TestAttachmentPublish(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.attachments.SetLive(live.NewPublisher(time.Now))
	l := livetest.Listen(t, e.pool)
	i := e.issue(t, issue.CreateInput{})
	member := e.users.Member.ID

	a := e.upload(t, e.users.Member, "shot.png", png, &i.ID)
	wantLive(t, liveEvents(t, e, l.Take(t), member), fmt.Sprintf("attachment create %s %s", a.ID, i.ID))

	// A pending upload belongs to no issue yet: nothing is sent until it is
	// linked, then the issue's attachment appears.
	pending := e.upload(t, e.users.Member, "log.txt", "log", nil)
	wantLive(t, liveEvents(t, e, l.Take(t), member))
	linked := e.issue(t, issue.CreateInput{AttachmentIDs: []uuid.UUID{pending.ID}})
	wantLive(t, liveEvents(t, e, l.Take(t), member), fmt.Sprintf("attachment create %s %s", pending.ID, linked.ID))

	if err := e.attachments.Delete(ctx, e.users.Member, a.ID); err != nil {
		t.Fatal(err)
	}
	wantLive(t, liveEvents(t, e, l.Take(t), member), fmt.Sprintf("attachment remove %s %s", a.ID, i.ID))

	other := e.upload(t, e.users.Member, "gone.txt", "gone", nil)
	if err := e.attachments.Delete(ctx, e.users.Member, other.ID); err != nil {
		t.Fatal(err)
	}
	wantLive(t, liveEvents(t, e, l.Take(t), member))
}
