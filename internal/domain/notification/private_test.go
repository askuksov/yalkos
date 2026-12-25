package notification_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/page"
	"github.com/askuksov/yalkos/internal/domain/project"
)

// privateProject creates a private project by the Admin b whose members are
// b and a; d is an outsider to it.
func (e env) privateProject(t *testing.T, key string) project.Project {
	t.Helper()
	ctx := context.Background()
	p, err := e.projects.Create(ctx, e.b, project.CreateInput{Key: key, Name: key, Visibility: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.projects.AddMember(ctx, e.b, p.ID, e.a.ID); err != nil {
		t.Fatal(err)
	}
	return p
}

// createIn creates an issue in a project.
func (e env) createIn(t *testing.T, actor account.User, projectID uuid.UUID, in issue.CreateInput) issue.Issue {
	t.Helper()
	in.ProjectID = &projectID
	if in.Title == "" {
		in.Title = "t"
	}
	is, err := e.issues.Create(context.Background(), actor, in)
	if err != nil {
		t.Fatal(err)
	}
	return is
}

// makePrivate makes a project private by the Admin b.
func (e env) makePrivate(t *testing.T, projectID uuid.UUID) {
	t.Helper()
	private := "private"
	if _, err := e.projects.Update(context.Background(), e.b, projectID, project.UpdateInput{Visibility: &private}); err != nil {
		t.Fatal(err)
	}
}

func (e env) addMember(t *testing.T, projectID uuid.UUID, u account.User) {
	t.Helper()
	if err := e.projects.AddMember(context.Background(), e.b, projectID, u.ID); err != nil {
		t.Fatal(err)
	}
}

func (e env) comment(t *testing.T, actor account.User, issueID uuid.UUID, body string) {
	t.Helper()
	if _, err := e.comments.Create(context.Background(), actor, issueID, body, nil); err != nil {
		t.Fatal(err)
	}
}

// notesOf are the notifications of an issue for one user.
func notesOf(t *testing.T, e env, issueID uuid.UUID, u account.User) []notification.Kind {
	t.Helper()
	return kinds(notes(t, e.pool, issueID))[u.ID]
}

func subscribed(t *testing.T, e env, issueID uuid.UUID, u account.User) bool {
	t.Helper()
	for _, s := range subscriptions(t, e.pool, issueID) {
		if s.User == u.ID {
			return true
		}
	}
	return false
}

func TestMentionOfOutsiderIsSilent(t *testing.T) {
	e := newEnv(t, notification.Options{})
	p := e.privateProject(t, "PRV")
	outsider, member := e.d, e.a

	is := e.createIn(t, e.b, p.ID, issue.CreateInput{Description: "for " + mention(outsider)})
	e.comment(t, e.b, is.ID, "ping "+mention(outsider)+" and "+mention(member))

	if got := notesOf(t, e, is.ID, outsider); len(got) != 0 {
		t.Errorf("outsider notifications = %v, want none", got)
	}
	if subscribed(t, e, is.ID, outsider) {
		t.Error("outsider was subscribed to an issue they cannot see")
	}
	if got := notesOf(t, e, is.ID, member); len(got) != 1 || got[0] != notification.KindMentioned {
		t.Errorf("member notifications = %v, want one mentioned", got)
	}
	if !subscribed(t, e, is.ID, member) {
		t.Error("mentioned member is not subscribed")
	}
}

func TestFollowersWhoLostAccessGetNothing(t *testing.T) {
	e := newEnv(t, notification.Options{})
	outsider := e.d
	is := e.createIn(t, e.b, e.p.ID, issue.CreateInput{})
	e.follow(t, is.ID, true, outsider)

	e.makePrivate(t, e.p.ID)
	e.comment(t, e.b, is.ID, "first")
	if got := notesOf(t, e, is.ID, outsider); len(got) != 0 {
		t.Fatalf("outsider notifications = %v, want none", got)
	}

	e.addMember(t, e.p.ID, outsider)
	e.comment(t, e.b, is.ID, "second")
	if got := notesOf(t, e, is.ID, outsider); len(got) != 1 || got[0] != notification.KindComment {
		t.Errorf("re-added follower notifications = %v, want one comment", got)
	}
}

func TestInboxHidesLostAccess(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	outsider := e.d
	for range 2 {
		e.createIn(t, e.b, e.p.ID, issue.CreateInput{Description: "for " + mention(outsider)})
	}
	first := 10
	inbox := func() int {
		t.Helper()
		res, err := e.svc.Inbox(ctx, outsider.ID, false, page.Args{First: &first})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Items)
	}
	unread := func() int {
		t.Helper()
		n, err := e.svc.UnreadCount(ctx, outsider.ID)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n, u := inbox(), unread(); n != 2 || u != 2 {
		t.Fatalf("before: inbox %d, unread %d, want 2 and 2", n, u)
	}

	e.makePrivate(t, e.p.ID)
	if n, u := inbox(), unread(); n != 0 || u != 0 {
		t.Errorf("hidden: inbox %d, unread %d, want 0 and 0", n, u)
	}
	// Reading everything reads only what the inbox shows.
	if err := e.svc.MarkAllRead(ctx, outsider.ID); err != nil {
		t.Fatal(err)
	}

	e.addMember(t, e.p.ID, outsider)
	if n, u := inbox(), unread(); n != 2 || u != 2 {
		t.Errorf("back: inbox %d, unread %d, want 2 and 2", n, u)
	}
}

func TestDispatchSkipsLostAccess(t *testing.T) {
	e := newBatchEnv(t, true)
	ctx := context.Background()
	outsider := e.d
	e.discordChannel(t, outsider)
	other, err := e.projects.Create(ctx, e.b, project.CreateInput{Key: "OTH", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	hidden := e.createIn(t, e.b, e.p.ID, issue.CreateInput{Title: "secret plans"})
	shown := e.createIn(t, e.b, other.ID, issue.CreateInput{Title: "open work"})
	e.add(t, outsider, hidden.ID, notification.KindAssigned, nil)
	e.add(t, outsider, shown.ID, notification.KindAssigned, nil)

	e.makePrivate(t, e.p.ID)
	e.later(2 * time.Minute)
	e.run(t, outsider)

	mails := e.emails(t)
	if len(mails) != 1 {
		t.Fatalf("emails = %+v, want one", mails)
	}
	if m := mails[0]; strings.Contains(m.text+m.html+m.subject, "secret plans") || strings.Contains(m.text+m.html, "YLK-") ||
		!strings.Contains(m.text, "OTH-1") {
		t.Errorf("email = %+v, want only OTH-1", m)
	}
	jobs := e.channelJobs(t)
	if len(jobs) != 1 {
		t.Fatalf("channel jobs = %+v, want one", jobs)
	}
	if d := jobs[0].args.Digest; d.TotalIssues != 1 || len(d.Issues) != 1 || d.Issues[0].Identifier != "OTH-1" {
		t.Errorf("channel digest = %+v, want only OTH-1", d)
	}
	if n := e.undispatched(t, outsider); n != 0 {
		t.Errorf("%d notifications left undispatched", n)
	}
}

func TestFollowHiddenIssueNotFound(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	p := e.privateProject(t, "PRV")
	is := e.createIn(t, e.b, p.ID, issue.CreateInput{})

	if err := e.svc.Subscribe(ctx, e.d.ID, is.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("outsider follow: err = %v, want not found", err)
	}
	if err := e.svc.Unsubscribe(ctx, e.d.ID, is.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("outsider unfollow: err = %v, want not found", err)
	}
	if subscribed(t, e, is.ID, e.d) {
		t.Error("outsider got a subscription row")
	}
	if err := e.svc.Subscribe(ctx, e.a.ID, is.ID); err != nil {
		t.Errorf("member follow: %v", err)
	}
	if err := e.svc.Subscribe(ctx, e.c.ID, is.ID); err != nil {
		t.Errorf("owner follow: %v", err)
	}
}

func TestDueSkipsHidden(t *testing.T) {
	e := newDueEnv(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	p := e.privateProject(t, "PRV")
	is := e.createIn(t, e.b, p.ID, issue.CreateInput{AssigneeID: &e.a.ID, DueDate: date("2026-03-11")})
	// A subscription left from before the project was private.
	e.follow(t, is.ID, true, e.d)

	e.check(t)
	k := kinds(dueNotes(t, e.env, is.ID))
	if len(k[e.d.ID]) != 0 {
		t.Errorf("outsider due notifications = %v, want none", k[e.d.ID])
	}
	if len(k[e.a.ID]) != 1 || len(k[e.b.ID]) != 1 {
		t.Errorf("due notifications = %v, want one each for assignee a and creator b", k)
	}
}

func TestMoveIntoPrivateTellsOutsiderAssigneeNothing(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	p := e.privateProject(t, "PRV")
	outsider := e.d
	is := e.createIn(t, e.b, e.p.ID, issue.CreateInput{AssigneeID: &outsider.ID})
	if got := notesOf(t, e, is.ID, outsider); len(got) != 1 || got[0] != notification.KindAssigned {
		t.Fatalf("outsider notifications = %v, want one assigned", got)
	}

	moved, err := e.issues.Move(ctx, e.b, is.ID, p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.AssigneeID != nil {
		t.Fatalf("assignee = %v, want unassigned by the move", moved.AssigneeID)
	}
	e.comment(t, e.b, is.ID, "after the move")
	if got := notesOf(t, e, is.ID, outsider); len(got) != 1 {
		t.Errorf("outsider notifications = %v, want only the first assigned", got)
	}
}

func TestMoveIntoPrivateSilencesOutsiderFollower(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	p := e.privateProject(t, "PRV")
	outsider := e.d
	is := e.createIn(t, e.b, e.p.ID, issue.CreateInput{})
	if err := e.svc.Subscribe(ctx, outsider.ID, is.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := e.issues.Move(ctx, e.b, is.ID, p.ID, nil); err != nil {
		t.Fatal(err)
	}
	e.comment(t, e.b, is.ID, "after the move")
	if got := notesOf(t, e, is.ID, outsider); len(got) != 0 {
		t.Fatalf("outsider notifications = %v, want none", got)
	}

	e.addMember(t, p.ID, outsider)
	e.comment(t, e.b, is.ID, "now a member")
	if got := notesOf(t, e, is.ID, outsider); len(got) != 1 || got[0] != notification.KindComment {
		t.Errorf("member notifications = %v, want one comment", got)
	}
}

func TestRemovedMemberGetsNoUnassigned(t *testing.T) {
	e := newEnv(t, notification.Options{})
	ctx := context.Background()
	p := e.privateProject(t, "PRV")
	gone := e.d
	e.addMember(t, p.ID, gone)
	is := e.createIn(t, e.b, p.ID, issue.CreateInput{AssigneeID: &gone.ID})

	if err := e.projects.RemoveMember(ctx, e.b, p.ID, gone.ID); err != nil {
		t.Fatal(err)
	}
	var assignee *uuid.UUID
	if err := e.pool.QueryRow(ctx, `SELECT assignee_id FROM issues WHERE id = $1`, is.ID).Scan(&assignee); err != nil {
		t.Fatal(err)
	}
	if assignee != nil {
		t.Fatalf("assignee = %v, want unassigned by the removal", assignee)
	}
	if k := notesOf(t, e, is.ID, gone); len(k) != 1 || k[0] != notification.KindAssigned {
		t.Errorf("removed member notifications = %v, want only the first assigned", k)
	}
}
