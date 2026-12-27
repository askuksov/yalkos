package store_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
)

func TestMigrateAppliesAll(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)

	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	current, latest, err := store.MigrationStatus(ctx, pool, db.Migrations())
	if err != nil {
		t.Fatalf("MigrationStatus: %v", err)
	}
	want := latestVersion(t)
	if current != want || latest != want {
		t.Errorf("status = current %d, latest %d; want %d, %d", current, latest, want, want)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.workspaces') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Error("table workspaces does not exist")
	}
}

func TestRollbackRevertsLatest(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)

	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	latest := latestVersion(t)
	indexExists := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('public.git_pull_requests_branch') IS NOT NULL`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	tableExists := func(table string) bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('public.' || $1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	inviteEmail := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_name = 'invites' AND column_name = 'email')`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	ciKind := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_name = 'git_ci_runs' AND column_name = 'kind')`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	if !ciKind() {
		t.Error("git_ci_runs.kind is missing after migrating")
	}
	if !indexExists() {
		t.Error("index git_pull_requests_branch is missing after migrating")
	}
	if !tableExists("email_messages") || !tableExists("password_resets") || !inviteEmail() {
		t.Error("email tables or invites.email are missing after migrating")
	}
	if v, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || v != latest {
		t.Fatalf("Rollback of the two-factor migration = %d, %v; want %d", v, err, latest)
	}
	var twoFactorLeft bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE (table_name = 'users' AND column_name LIKE 'totp%')
				OR (table_name = 'workspaces' AND column_name = 'require_two_factor'))
		OR to_regclass('public.recovery_codes') IS NOT NULL
		OR to_regclass('public.two_factor_challenges') IS NOT NULL`).Scan(&twoFactorLeft); err != nil {
		t.Fatal(err)
	}
	if twoFactorLeft {
		t.Error("two-factor columns or tables still exist after rolling back their migration")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO email_messages (kind, recipient, subject, status, created_at)
		VALUES ('security', 'a@example.com', 's', 'pending', now())`); err == nil {
		t.Error("email_messages accepts a security notice after rolling back the two-factor migration")
	}
	latest--
	// The milestone lead cleanup is a one-off data fix: its rollback changes
	// nothing.
	if v, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || v != latest {
		t.Fatalf("Rollback of the milestone lead cleanup = %d, %v; want %d", v, err, latest)
	}
	latest--
	if v, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || v != latest {
		t.Fatalf("Rollback of the project visibility migration = %d, %v; want %d", v, err, latest)
	}
	var visibilityLeft bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_name = 'projects' AND column_name = 'visibility')
		OR EXISTS (SELECT 1 FROM pg_proc WHERE proname IN ('can_see_project', 'visible_project_ids'))
		OR to_regclass('public.project_members_user') IS NOT NULL`).Scan(&visibilityLeft); err != nil {
		t.Fatal(err)
	}
	if visibilityLeft {
		t.Error("projects.visibility, its functions or project_members_user still exist after rolling back its migration")
	}
	if !tableExists("notifications") {
		t.Error("earlier tables are gone after rolling back the project visibility migration")
	}
	latest--
	if v, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || v != latest {
		t.Fatalf("Rollback of the notifications migration = %d, %v; want %d", v, err, latest)
	}
	for _, table := range []string{"issue_subscriptions", "notifications", "notification_channels", "notification_prefs",
		"issue_due_notices", "telegram_link_codes", "telegram_state"} {
		if tableExists(table) {
			t.Errorf("table %s still exists after rolling back the notifications migration", table)
		}
	}
	if !ciKind() || !tableExists("email_messages") {
		t.Error("earlier tables are gone after rolling back the notifications migration")
	}
	// The kinds of email are back to the two the earlier migration allowed.
	if _, err := pool.Exec(ctx, `INSERT INTO email_messages (kind, recipient, subject, status, created_at)
		VALUES ('notification', 'a@example.com', 's', 'pending', now())`); err == nil {
		t.Error("email_messages accepts a notification after rolling back the notifications migration")
	}
	latest--
	version, err := store.Rollback(ctx, pool, db.Migrations())
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if version != latest {
		t.Errorf("rolled back version = %d, want %d", version, latest)
	}
	if ciKind() {
		t.Error("git_ci_runs.kind still exists after rolling back its migration")
	}
	if !tableExists("email_messages") || !tableExists("password_resets") || !inviteEmail() {
		t.Error("email tables or invites.email are gone after rolling back the CI kind migration")
	}
	current, last, err := store.MigrationStatus(ctx, pool, db.Migrations())
	if err != nil {
		t.Fatalf("MigrationStatus: %v", err)
	}
	if current != latest-1 || last != latestVersion(t) {
		t.Errorf("status = current %d, latest %d; want %d, %d", current, last, latest-1, latestVersion(t))
	}
	if version, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || version != latest-1 {
		t.Fatalf("second Rollback = %d, %v; want %d", version, err, latest-1)
	}
	for _, table := range []string{"email_messages", "password_resets"} {
		if tableExists(table) {
			t.Errorf("table %s still exists after rolling back the email migration", table)
		}
	}
	if inviteEmail() {
		t.Error("invites.email still exists after rolling back the email migration")
	}
	if !indexExists() {
		t.Error("index git_pull_requests_branch is gone after rolling back the email migration")
	}
	if version, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || version != latest-2 {
		t.Fatalf("third Rollback = %d, %v; want %d", version, err, latest-2)
	}
	if indexExists() {
		t.Error("index git_pull_requests_branch still exists after rolling back its migration")
	}
	constraint := func(name string) string {
		t.Helper()
		var def string
		if err := pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = $1`, name).Scan(&def); err != nil {
			t.Fatal(err)
		}
		return def
	}
	if def := constraint("git_connections_provider_check"); strings.Contains(def, "github") {
		t.Errorf("git_connections provider check still allows github after rolling back its migration: %s", def)
	}
	if def := constraint("git_events_status_check"); !strings.Contains(def, "limited") {
		t.Errorf("git_events status check lost limited too early: %s", def)
	}
	if version, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || version != latest-3 {
		t.Fatalf("fourth Rollback = %d, %v; want %d", version, err, latest-3)
	}
	if def := constraint("git_events_status_check"); strings.Contains(def, "limited") {
		t.Errorf("git_events status check still allows limited after rolling back its migration: %s", def)
	}
	if version, err := store.Rollback(ctx, pool, db.Migrations()); err != nil || version != latest-4 {
		t.Fatalf("fifth Rollback = %d, %v; want %d", version, err, latest-4)
	}
	for table, wantExists := range map[string]bool{"webhooks": true, "river_job": true, "import_sources": true, "git_connections": false, "git_events": false} {
		if exists := tableExists(table); exists != wantExists {
			t.Errorf("table %s exists = %v after rolling back the git hosting migration, want %v", table, exists, wantExists)
		}
	}
	var names bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'audit_events' AND column_name = 'names')`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if !names {
		t.Error("audit_events.names is gone after rolling back the git hosting migration")
	}
}

// Reports of a commit status are told from workflow runs by the external id
// each hosting gives them: GitHub's start with "status:", Bitbucket reports
// only build statuses.
func TestCIKindBackfill(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)

	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// The two-factor, milestone lead, project visibility and notifications
	// migrations first, then the one under test.
	for range 5 {
		if _, err := store.Rollback(ctx, pool, db.Migrations()); err != nil {
			t.Fatalf("Rollback: %v", err)
		}
	}
	var workspace string
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('w') RETURNING id::text`).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	repository := func(provider string) string {
		t.Helper()
		var connection, repo string
		if err := pool.QueryRow(ctx, `INSERT INTO git_connections (workspace_id, provider, name, secret, created_at, updated_at)
			VALUES ($1, $2, $2, 's', now(), now()) RETURNING id::text`, workspace, provider).Scan(&connection); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO git_repositories (connection_id, external_id, full_name, url, created_at, updated_at)
			VALUES ($1, '1', 'a/b', 'https://x.test/a/b', now(), now()) RETURNING id::text`, connection).Scan(&repo); err != nil {
			t.Fatal(err)
		}
		return repo
	}
	run := func(repo, externalID string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO git_ci_runs (repository_id, external_id, name, status, commit_sha, url, source_updated_at)
			VALUES ($1, $2, 'build', 'passed', 'abc', 'https://x.test', now())`, repo, externalID); err != nil {
			t.Fatal(err)
		}
	}
	github, bitbucket := repository("github"), repository("bitbucket")
	run(github, "status:abc:build")
	run(github, "123")
	run(bitbucket, "abc:key")

	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	got := map[string]string{}
	rows, err := pool.Query(ctx, `SELECT external_id, kind FROM git_ci_runs`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			t.Fatal(err)
		}
		got[id] = kind
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"status:abc:build": "status", "123": "run", "abc:key": "status"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("kinds = %v, want %v", got, want)
	}
}

func TestRollbackWithoutMigrations(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)

	version, err := store.Rollback(ctx, pool, db.Migrations())
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if version != 0 {
		t.Errorf("rolled back version = %d, want 0", version)
	}
}

func TestMigrateIdempotent(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)

	for i := range 2 {
		if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
			t.Fatalf("Migrate #%d: %v", i+1, err)
		}
	}
	current, _, err := store.MigrationStatus(ctx, pool, db.Migrations())
	if want := latestVersion(t); err != nil || current != want {
		t.Fatalf("current = %d, err = %v; want %d, nil", current, err, want)
	}
}

func TestMigrateConcurrent(t *testing.T) {
	ctx := context.Background()
	url, pool := testdb.New(t)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			p, err := store.Connect(ctx, url)
			if err != nil {
				errs[i] = err
				return
			}
			defer p.Close()
			errs[i] = store.Migrate(ctx, p, db.Migrations())
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("Migrate #%d: %v", i+1, err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM goose_db_version WHERE version_id = 1 AND is_applied`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("version 1 applied %d times, want 1", n)
	}
}

func TestReady(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)

	err := store.Ready(ctx, pool, db.Migrations())
	wantMsg := fmt.Sprintf("current 0, latest %d", latestVersion(t))
	if !errors.Is(err, store.ErrMigrationsPending) || !strings.Contains(err.Error(), wantMsg) {
		t.Fatalf("Ready before migrate = %v, want ErrMigrationsPending (%s)", err, wantMsg)
	}
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := store.Ready(ctx, pool, db.Migrations()); err != nil {
		t.Fatalf("Ready after migrate = %v, want nil", err)
	}
}

func TestConnectUnreachable(t *testing.T) {
	start := time.Now()
	_, err := store.Connect(context.Background(), "postgres://u:p@127.0.0.1:1/x?sslmode=disable")
	if err == nil {
		t.Fatal("Connect to closed port succeeded")
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Errorf("Connect took %v, want ≤ 6s", d)
	}
}

// latestVersion is the number of embedded migrations: the *.sql files (numbered
// 00001, 00002, ...) plus the Go step that creates the River tables.
func latestVersion(t *testing.T) int64 {
	t.Helper()
	files, err := fs.Glob(db.Migrations(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	return int64(len(files)) + 1 // +1: the River Go step is not a *.sql file
}
