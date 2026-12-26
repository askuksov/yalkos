package store_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/testdb"
)

// A lead stored before the rule who cannot see the private project loses the
// lead on upgrade; leads who see it, and leads of workspace projects, stay.
func TestMigrationClearsHiddenLeads(t *testing.T) {
	ctx := context.Background()
	_, pool := testdb.New(t)
	p, err := goose.NewProvider(goose.DialectPostgres, stdlib.OpenDBFromPool(pool), db.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	if _, err := p.UpTo(ctx, 16); err != nil {
		t.Fatal(err)
	}
	ws := insertWorkspace(t, pool)
	user := func(email, role string) string {
		id, err := insertUser(pool, ws, email, role)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	admin, member, outsider := user("a@x.io", "admin"), user("m@x.io", "member"), user("o@x.io", "member")
	open := insertProject(t, pool, ws, "OPN")
	secret := insertProject(t, pool, ws, "PRV")
	if _, err := pool.Exec(ctx, `UPDATE projects SET visibility = 'private' WHERE id = $1`, secret); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id, created_at) VALUES ($1, $2, now())`, secret, member); err != nil {
		t.Fatal(err)
	}
	milestone := func(project, name, lead string) string {
		return scanID(t, pool, `INSERT INTO milestones (project_id, name, lead_id, sort_order, created_at, updated_at)
			VALUES ($1, $2, $3, 0, now(), now()) RETURNING id::text`, project, name, lead)
	}
	hidden := milestone(secret, "hidden", outsider)
	byMember := milestone(secret, "member", member)
	byAdmin := milestone(secret, "admin", admin)
	inOpen := milestone(open, "open", outsider)

	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{hidden: "", byMember: member, byAdmin: admin, inOpen: outsider} {
		var got string
		if err := pool.QueryRow(ctx, `SELECT coalesce(lead_id::text, '') FROM milestones WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("milestone %s lead = %q, want %q", id, got, want)
		}
	}
}
