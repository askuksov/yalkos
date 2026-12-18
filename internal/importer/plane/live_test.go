package plane

import (
	"context"
	"testing"

	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/live/livetest"
)

func wantResets(t *testing.T, got []live.Event, n int) {
	t.Helper()
	if len(got) != n {
		t.Fatalf("events = %+v, want %d reset(s)", got, n)
	}
	for _, e := range got {
		if e.Kind != live.KindReset || e.Via != "cli" {
			t.Errorf("event = %+v, want a reset from the command line", e)
		}
	}
}

func TestImportSendsOneReset(t *testing.T) {
	e := newIssueEnv(t)
	l := livetest.Listen(t, e.pool)

	_, err := Run(context.Background(), RunOptions{
		Client: e.client, Pool: e.pool, Store: e.store, MaxUpload: e.maxUpload, Actor: e.users.Owner,
		URL: "http://plane.example.invalid", Workspace: fakeWorkspace, DryRun: true, Now: e.clock,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	wantResets(t, l.Take(t), 0)

	e.mustRunAll(t)
	wantResets(t, l.Take(t), 1)
}

func TestImportStoppedAfterWritingSendsReset(t *testing.T) {
	e := newIssueEnv(t)
	l := livetest.Listen(t, e.pool)
	e.fake.failOn("projects/p-alp/work-items/i-alp-1/attachments/at-alp-1-log/", 502, 99)
	if _, err := e.runAll(t, nil, nil); err == nil {
		t.Fatal("Run: want an error")
	}
	if n := e.count(t, `SELECT count(*) FROM projects`); n == 0 {
		t.Fatal("projects = 0, want the base written before the error")
	}
	wantResets(t, l.Take(t), 1)
}
