package notification_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

type sub struct {
	User       uuid.UUID
	Reason     string
	Subscribed bool
}

func subscriptions(t *testing.T, pool *pgxpool.Pool, issueID uuid.UUID) []sub {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT user_id, reason, subscribed FROM issue_subscriptions WHERE issue_id = $1 ORDER BY reason, user_id`, issueID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []sub
	for rows.Next() {
		var s sub
		if err := rows.Scan(&s.User, &s.Reason, &s.Subscribed); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func sorted(s []sub) []sub {
	slices.SortFunc(s, func(a, b sub) int {
		if a.Reason != b.Reason {
			if a.Reason < b.Reason {
				return -1
			}
			return 1
		}
		return slices.Compare(a.User[:], b.User[:])
	})
	return s
}

func TestMigrationBackfillsSubscriptions(t *testing.T) {
	ctx := context.Background()
	pool, users, clock := testfx.New(t)
	projects := project.New(pool, clock)
	other, err := projects.Create(ctx, users.Admin, project.CreateInput{Key: "OTH", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := projects.Create(ctx, users.Admin, project.CreateInput{Key: "YLK", Name: "Yalkos"})
	if err != nil {
		t.Fatal(err)
	}
	issues := issue.New(pool, projects, clock)
	c, a, x, y := users.Owner, users.Admin, users.Member, testfx.AddUser(t, pool, users.Owner, account.RoleMember)
	is, err := issues.Create(ctx, c, issue.CreateInput{ProjectID: &p.ID, Title: "t", AssigneeID: &a.ID})
	if err != nil {
		t.Fatal(err)
	}
	// A project the backfill is not asked about.
	untouched, err := issues.Create(ctx, c, issue.CreateInput{ProjectID: &other.ID, Title: "u"})
	if err != nil {
		t.Fatal(err)
	}
	for _, author := range []uuid.UUID{x.ID, x.ID, y.ID, c.ID} {
		if _, err := pool.Exec(ctx, `INSERT INTO comments (issue_id, author_id, body, created_at, updated_at)
			VALUES ($1, $2, 'b', now(), now())`, is.ID, author); err != nil {
			t.Fatal(err)
		}
	}
	// A soft-deleted issue is subscribed too, so a restore keeps its people.
	gone, err := issues.Create(ctx, c, issue.CreateInput{ProjectID: &p.ID, Title: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE issues SET deleted_at = now() WHERE id = $1`, gone.ID); err != nil {
		t.Fatal(err)
	}
	// Whoever unfollowed before stays unfollowed.
	if _, err := pool.Exec(ctx, `INSERT INTO issue_subscriptions (issue_id, user_id, reason, subscribed, created_at, updated_at)
		VALUES ($1, $2, 'manual', false, now(), now())`, is.ID, y.ID); err != nil {
		t.Fatal(err)
	}
	qs := q.New(pool)
	if err := qs.BackfillIssueSubscriptions(ctx, p.ID); err != nil {
		t.Fatalf("BackfillIssueSubscriptions: %v", err)
	}

	want := sorted([]sub{
		{c.ID, "creator", true},
		{a.ID, "assignee", true},
		{x.ID, "comment", true},
		{y.ID, "manual", false},
	})
	if got := sorted(subscriptions(t, pool, is.ID)); !slices.Equal(got, want) {
		t.Fatalf("subscriptions = %+v, want %+v", got, want)
	}
	if got := subscriptions(t, pool, gone.ID); !slices.Equal(got, []sub{{c.ID, "creator", true}}) {
		t.Errorf("soft-deleted issue subscriptions = %+v", got)
	}
	if got := subscriptions(t, pool, untouched.ID); len(got) != 0 {
		t.Errorf("another project's issue subscriptions = %+v, want none", got)
	}

	// Running it again adds nothing and changes nothing.
	if err := qs.BackfillIssueSubscriptions(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if got := sorted(subscriptions(t, pool, is.ID)); !slices.Equal(got, want) {
		t.Errorf("subscriptions after a second run = %+v, want %+v", got, want)
	}
}
