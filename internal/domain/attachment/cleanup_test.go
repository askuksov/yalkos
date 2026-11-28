package attachment_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/blob"
	"github.com/askuksov/yalkos/internal/domain/attachment"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testfx"
)

// tracedAttachments returns an attachment service on a second pool over the
// same database and store whose statements go through tracer.
func (e env) tracedAttachments(t *testing.T, tracer pgx.QueryTracer, locks *blob.Locks) *attachment.Service {
	t.Helper()
	cfg := e.pool.Config()
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return attachment.New(pool, e.issues, e.store, locks, 1<<20, e.clock.now)
}

// Stored files that have a blob row cost no statement of their own: only
// files without a row are checked one by one.
func TestCleanupChecksStoredFilesInBatches(t *testing.T) {
	// An orphan is checked in a transaction of its own under its blob lock:
	// begin, lock, recheck, commit.
	const perOrphan = 4
	// extra is the fewest statements of a Cleanup over n referenced and n
	// orphan old files, less those of the orphans.
	extra := func(n int) int64 {
		e := newEnv(t)
		ctx := context.Background()
		counter := &testfx.StmtCounter{}
		svc := e.tracedAttachments(t, counter, &blob.Locks{})
		var least int64 = -1
		for run := range 3 {
			old := e.clock.now().Add(-72 * time.Hour)
			var referenced, orphans []string
			for i := range n {
				data := fmt.Sprintf("referenced %d/%d/%d", n, run, i)
				it := e.issue(t, issue.CreateInput{})
				e.upload(t, e.users.Member, "a.bin", data, &it.ID)
				referenced = append(referenced, e.blobPath(data))
				orphans = append(orphans, e.blobPath(fmt.Sprintf("orphan %d/%d/%d", n, run, i)))
			}
			for _, path := range slices.Concat(referenced, orphans) {
				touch(t, path, old)
			}
			before := counter.N()
			r, err := svc.Cleanup(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if used := counter.N() - before; least < 0 || used < least {
				least = used
			}
			if r.Files != n {
				t.Errorf("%d+%d files, run %d: removed %d, want %d", n, n, run, r.Files, n)
			}
			for _, path := range orphans {
				if exists(path) {
					t.Errorf("orphan file kept: %s", path)
				}
			}
			for _, path := range referenced {
				if !exists(path) {
					t.Errorf("referenced file removed: %s", path)
				}
			}
		}
		return least - perOrphan*int64(n)
	}
	two, ten := extra(2), extra(10)
	if two != ten {
		t.Errorf("statements besides %d per orphan: 2+2 files = %d, 10+10 files = %d; want equal", perOrphan, two, ten)
	}
}

// Control: more stale files than one batch holds are all checked.
func TestCleanupSweepsMoreFilesThanOneBatch(t *testing.T) {
	e := newEnv(t)
	keep := e.keepBlobRow(t)
	old := e.clock.now().Add(-72 * time.Hour)
	touch(t, keep, old)
	var orphans []string
	for i := range 1001 {
		path := e.blobPath(fmt.Sprintf("orphan %d", i))
		touch(t, path, old)
		orphans = append(orphans, path)
	}
	r, err := e.attachments.Cleanup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != len(orphans) {
		t.Errorf("removed %d files, want %d", r.Files, len(orphans))
	}
	for _, path := range orphans {
		if exists(path) {
			t.Fatalf("orphan file kept: %s", path)
		}
	}
	if !exists(keep) {
		t.Error("referenced file removed")
	}
}

// A file found without a row is kept when its row appears before Cleanup
// takes its hash lock: an upload commits its file before inserting the row.
func TestCleanupKeepsFileWhoseRowAppearsBeforeTheLock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	old := e.clock.now().Add(-72 * time.Hour)
	touch(t, e.keepBlobRow(t), old)
	const data = "late row"
	path := e.blobPath(data)
	touch(t, path, old)
	sum := sha256.Sum256([]byte(data))

	read := make(chan struct{}, 1)
	tracer := &testfx.StmtCounter{Ended: func(sql string) {
		if strings.Contains(sql, "-- name: ExistingBlobs ") {
			select {
			case read <- struct{}{}:
			default:
			}
		}
	}}
	locks := &blob.Locks{}
	svc := e.tracedAttachments(t, tracer, locks)
	unlock := sync.OnceFunc(locks.Lock(sum[:]))
	defer unlock()

	type result struct {
		r   attachment.CleanupResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := svc.Cleanup(ctx)
		done <- result{r, err}
	}()
	select {
	case <-read:
	case <-time.After(10 * time.Second):
		unlock()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		t.Fatal("Cleanup did not read the blob rows of the stored files")
	}
	// The upload's row lands after the batch read, before the lock is free.
	if _, err := e.pool.Exec(ctx, `INSERT INTO blobs (sha256, size, content_type, created_at) VALUES ($1, $2, 'application/octet-stream', $3)`,
		sum[:], len(data), e.clock.now()); err != nil {
		t.Fatal(err)
	}
	unlock()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.r.Files != 0 || !exists(path) {
			t.Errorf("file whose row appeared before the lock: exists %v, result %+v", exists(path), res.r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Cleanup did not finish after the lock was released")
	}
}

// holdBlobLock takes the database lock of the hash of data in a transaction
// of its own, as an import does while it adds a blob row, and returns its
// release.
func (e env) holdBlobLock(t *testing.T, data string) func() {
	t.Helper()
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(data))
	if err := attachment.LockBlob(ctx, q.New(tx), sum[:]); err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { _ = tx.Rollback(ctx) })
	t.Cleanup(release)
	return release
}

// Another process (an import) that holds the database lock of a hash keeps
// the cleanup from removing that blob row and its file, or that stored file
// without a row, until it is done.
func TestCleanupWaitsForTheBlobLockOfAnotherProcess(t *testing.T) {
	for _, tc := range []struct {
		name string
		// prepare makes data's file removable by Cleanup.
		prepare func(e env, data string)
		blobs   int
		files   int
	}{
		{
			name: "unreferenced blob",
			prepare: func(e env, data string) {
				e.upload(t, e.users.Member, "old.bin", data, nil)
				e.clock.add(26 * time.Hour)
			},
			blobs: 1,
		},
		{
			name: "stored file without a row",
			prepare: func(e env, data string) {
				touch(t, e.keepBlobRow(t), e.clock.now().Add(-72*time.Hour))
				touch(t, e.blobPath(data), e.clock.now().Add(-72*time.Hour))
			},
			files: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			const data = "held by an import"
			tc.prepare(e, data)
			release := e.holdBlobLock(t, data)

			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			if r, _ := e.attachments.Cleanup(ctx); r.Blobs != 0 || r.Files != 0 || !exists(e.blobPath(data)) {
				t.Fatalf("while locked: result %+v, file kept %v; want nothing removed", r, exists(e.blobPath(data)))
			}
			release()
			r, err := e.attachments.Cleanup(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if r.Blobs != tc.blobs || r.Files != tc.files || exists(e.blobPath(data)) {
				t.Errorf("after the lock: result %+v, file kept %v; want it removed", r, exists(e.blobPath(data)))
			}
		})
	}
}
