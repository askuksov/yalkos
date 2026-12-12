package gitlink_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

var secretRe = regexp.MustCompile(`^yal_wh_[0-9A-Za-z]{40}$`)

type env struct {
	pool     *pgxpool.Pool
	users    testfx.Users
	svc      *gitlink.Service
	projects *project.Service
	issues   *issue.Service
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool, users, clock := testfx.New(t)
	projects := project.New(pool, clock)
	return env{
		pool: pool, users: users, projects: projects, issues: issue.New(pool, projects, clock),
		svc: gitlink.New(pool, gitlink.Options{Now: clock, BaseURL: "http://yalkos.test"}),
	}
}

func (e env) connection(t *testing.T, name string) (gitlink.Connection, string) {
	t.Helper()
	c, secret, err := e.svc.Create(context.Background(), e.users.Admin, gitlink.CreateInput{Name: name, Provider: gitlink.ProviderForgejo})
	if err != nil {
		t.Fatalf("Create %q: %v", name, err)
	}
	return c, secret
}

func (e env) issue(t *testing.T, key string) issue.Issue {
	t.Helper()
	ctx := context.Background()
	p, err := e.projects.Get(ctx, key)
	if err != nil {
		p, err = e.projects.Create(ctx, e.users.Admin, project.CreateInput{Key: key, Name: key})
		if err != nil {
			t.Fatal(err)
		}
	}
	i, err := e.issues.Create(ctx, e.users.Admin, issue.CreateInput{ProjectID: &p.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func wantInput(t *testing.T, err error, field string, reason kit.Reason) {
	t.Helper()
	var ie *kit.InputError
	if !errors.As(err, &ie) || ie.Field != field || ie.Reason != reason {
		t.Fatalf("err = %v, want InputError %s/%s", err, field, reason)
	}
}

func wantPgCode(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("err = %v, want pg code %s", err, code)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// repoWithBranch inserts a repository with one branch under the connection.
func repoWithBranch(t *testing.T, pool *pgxpool.Pool, conn uuid.UUID) (repo, branch uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx, `INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at)
		VALUES ($1, '1', 'o/r', 'https://f.test/o/r', now(), now()) RETURNING id`, conn).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO git_branches (repository_id, name, head_sha, url, updated_at)
		VALUES ($1, 'b', 'abc', 'u', now()) RETURNING id`, repo).Scan(&branch); err != nil {
		t.Fatal(err)
	}
	return repo, branch
}

func TestCreateGitConnection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, secret := e.connection(t, " Forgejo ")
	if !secretRe.MatchString(secret) {
		t.Fatalf("secret = %q", secret)
	}
	if c.Name != "Forgejo" || c.Provider != gitlink.ProviderForgejo || !c.Enabled {
		t.Fatalf("connection = %+v", c)
	}
	list, err := e.svc.List(ctx, e.users.Owner)
	if err != nil || len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("List = %+v, %v", list, err)
	}
	got, err := e.svc.Get(ctx, e.users.Admin, c.ID)
	if err != nil || got.ID != c.ID || got.Repositories != 0 || got.LastEventAt != nil {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if want := "http://yalkos.test/api/git/" + c.ID.String(); e.svc.WebhookURL(c.ID) != want {
		t.Fatalf("WebhookURL = %q, want %q", e.svc.WebhookURL(c.ID), want)
	}
}

func TestGitConnectionsAdminOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, _ := e.connection(t, "f")
	m := e.users.Member
	_, _, err := e.svc.Create(ctx, m, gitlink.CreateInput{Name: "x", Provider: gitlink.ProviderForgejo})
	errs := map[string]error{"Create": err}
	_, errs["List"] = e.svc.List(ctx, m)
	_, errs["Get"] = e.svc.Get(ctx, m, c.ID)
	_, errs["Update"] = e.svc.Update(ctx, m, c.ID, gitlink.Patch{})
	_, errs["RotateSecret"] = e.svc.RotateSecret(ctx, m, c.ID)
	errs["Delete"] = e.svc.Delete(ctx, m, c.ID)
	for name, err := range errs {
		if !errors.Is(err, kit.ErrForbidden) {
			t.Errorf("%s: err = %v, want forbidden", name, err)
		}
	}
}

func TestGitConnectionValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.users.Admin
	_, _, err := e.svc.Create(ctx, a, gitlink.CreateInput{Name: "  ", Provider: gitlink.ProviderForgejo})
	wantInput(t, err, "name", kit.ReasonRequired)
	_, _, err = e.svc.Create(ctx, a, gitlink.CreateInput{Name: strings.Repeat("я", 101), Provider: gitlink.ProviderForgejo})
	wantInput(t, err, "name", kit.ReasonTooLong)
	_, _, err = e.svc.Create(ctx, a, gitlink.CreateInput{Name: "g", Provider: "nope"})
	wantInput(t, err, "provider", kit.ReasonInvalidFormat)
	for i := range 50 {
		e.connection(t, fmt.Sprint("c", i))
	}
	_, _, err = e.svc.Create(ctx, a, gitlink.CreateInput{Name: "one more", Provider: gitlink.ProviderForgejo})
	wantInput(t, err, "name", kit.ReasonTooMany)
}

func TestUpdateGitConnection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, _ := e.connection(t, "f")
	name, off := "renamed", false
	got, err := e.svc.Update(ctx, e.users.Admin, c.ID, gitlink.Patch{Name: &name, Enabled: &off})
	if err != nil || got.Name != "renamed" || got.Enabled {
		t.Fatalf("Update = %+v, %v", got, err)
	}
	empty := ""
	_, err = e.svc.Update(ctx, e.users.Admin, c.ID, gitlink.Patch{Name: &empty})
	wantInput(t, err, "name", kit.ReasonRequired)
	_, err = e.svc.Update(ctx, e.users.Admin, uuid.New(), gitlink.Patch{})
	var nf kit.NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("unknown id: err = %v", err)
	}
}

func TestRotateGitSecret(t *testing.T) {
	e := newEnv(t)
	c, old := e.connection(t, "f")
	secret, err := e.svc.RotateSecret(context.Background(), e.users.Admin, c.ID)
	if err != nil || !secretRe.MatchString(secret) || secret == old {
		t.Fatalf("RotateSecret = %q, %v (old %q)", secret, err, old)
	}
	if n := count(t, e.pool, `SELECT count(*) FROM git_connections WHERE id = $1 AND secret = $2`, c.ID, secret); n != 1 {
		t.Fatalf("stored secret not updated")
	}
}

func TestDeleteGitConnectionCascades(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, _ := e.connection(t, "f")
	i := e.issue(t, "ENG")
	_, branch := repoWithBranch(t, e.pool, c.ID)
	if _, err := e.pool.Exec(ctx, `INSERT INTO git_links (issue_id, branch_id, source, created_at) VALUES ($1, $2, 'branch', now())`, i.ID, branch); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, e.users.Admin, c.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"git_connections", "git_repositories", "git_branches", "git_links"} {
		if n := count(t, e.pool, "SELECT count(*) FROM "+table); n != 0 {
			t.Errorf("%s has %d rows after delete", table, n)
		}
	}
	err := e.svc.Delete(ctx, e.users.Admin, c.ID)
	var nf kit.NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("second delete: err = %v", err)
	}
}

func TestGitLinksOneTargetOneObject(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, _ := e.connection(t, "f")
	i := e.issue(t, "ENG")
	repo, branch := repoWithBranch(t, e.pool, c.ID)
	var commit uuid.UUID
	if err := e.pool.QueryRow(ctx, `INSERT INTO git_commits (repository_id, sha, title, url, author, committed_at)
		VALUES ($1, 'abc', 't', 'u', 'a', now()) RETURNING id`, repo).Scan(&commit); err != nil {
		t.Fatal(err)
	}
	const ins = `INSERT INTO git_links (issue_id, comment_id, branch_id, commit_id, source, created_at) VALUES ($1, $2, $3, $4, $5, now())`
	if _, err := e.pool.Exec(ctx, ins, i.ID, nil, branch, nil, "branch"); err != nil {
		t.Fatalf("valid link: %v", err)
	}
	_, err := e.pool.Exec(ctx, ins, i.ID, nil, branch, nil, "branch")
	wantPgCode(t, err, "23505")
	_, err = e.pool.Exec(ctx, ins, i.ID, nil, branch, commit, "branch")
	wantPgCode(t, err, "23514")
	_, err = e.pool.Exec(ctx, ins, nil, nil, branch, nil, "branch")
	wantPgCode(t, err, "23514")
	_, err = e.pool.Exec(ctx, ins, i.ID, nil, branch, nil, "tag")
	wantPgCode(t, err, "23514")
}

// Editing a connection does not wait for its events being applied (apply
// holds a key share lock on the connection); deleting it does.
func TestUpdateDoesNotWaitForApply(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, _ := e.connection(t, "f")
	var eventID uuid.UUID
	if err := e.pool.QueryRow(ctx, `INSERT INTO git_events (connection_id, event, status, payload, received_at)
		VALUES ($1, 'push', 'pending', '{}', now()) RETURNING id`, c.ID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	holder, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := q.New(holder).LockGitConnectionOfEvent(ctx, eventID); err != nil {
		t.Fatal(err)
	}
	// Each call gets a deadline, so a lock wait cannot hang the suite.
	run := func(fn func(context.Context) error) <-chan error {
		done := make(chan error, 1)
		go func() {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			done <- fn(cctx)
		}()
		return done
	}
	name := "renamed"
	updated := run(func(cctx context.Context) error {
		_, err := e.svc.Update(cctx, e.users.Admin, c.ID, gitlink.Patch{Name: &name})
		return err
	})
	select {
	case err := <-updated:
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	case <-time.After(2 * time.Second):
		_ = holder.Rollback(ctx)
		<-updated
		t.Fatal("Update waited for the lock apply holds")
	}
	rotated := run(func(cctx context.Context) error {
		_, err := e.svc.RotateSecret(cctx, e.users.Admin, c.ID)
		return err
	})
	select {
	case err := <-rotated:
		if err != nil {
			t.Fatalf("RotateSecret: %v", err)
		}
	case <-time.After(2 * time.Second):
		_ = holder.Rollback(ctx)
		<-rotated
		t.Fatal("RotateSecret waited for the lock apply holds")
	}
	deleted := run(func(cctx context.Context) error { return e.svc.Delete(cctx, e.users.Admin, c.ID) })
	// Wait until Delete blocks on a lock, then let it go by ending the holder.
	waiting := func() bool {
		return count(t, e.pool, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	}
	deadline := time.Now().Add(5 * time.Second)
	for !waiting() {
		select {
		case err := <-deleted:
			t.Fatalf("Delete did not wait for the lock apply holds: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			_ = holder.Rollback(ctx)
			<-deleted
			t.Fatal("Delete neither finished nor waited for a lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-deleted:
		if err != nil {
			t.Fatalf("Delete: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Delete did not finish after the lock was released")
	}
	if n := count(t, e.pool, `SELECT count(*) FROM git_connections WHERE id = $1`, c.ID); n != 0 {
		t.Fatal("connection not deleted")
	}
}
