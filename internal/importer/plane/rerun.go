package plane

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/blob"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// NewComments adds the comments written in Plane since an earlier import to
// the imported issues Plane changed since (ProjectPlan.Changed), after Base:
// one comments request per issue, then the comments not in the import map
// are created with their images, like Issues creates them, and the Plane
// updated_at of the issue is recorded, all in one transaction per issue. The
// issue's own fields stay as they are. Each changed issue's report entry
// gets the number added; an issue (or project) deleted in Yalkos is skipped,
// keeps its recorded updated_at, is reported as deleted and leaves the
// changed list. Nothing is added to an issue in a project archived in Yalkos
// (the project the issue is in now, which a move may have changed): the issue
// keeps its recorded updated_at, leaves the changed list, and the project is
// listed as archived. progress (may be nil) is called every 50 changed issues
// and at the end of each project that has any, with the project key and the
// changed issues done and in total.
func (w *Writer) NewComments(ctx context.Context, c *Client, store blob.Store, maxUpload int64, p Plan, ex *Existing,
	progress func(key string, done, total int)) error {
	if progress == nil {
		progress = func(string, int, int) {}
	}
	pw := w.newProjectWriter(c, store, maxUpload, p, ex)
	for i := range p.Projects {
		pp := &p.Projects[i]
		if len(pp.Changed) == 0 {
			continue
		}
		if _, ok := ex.mapped(kindProject, pp.Data.ID); !ok {
			// Deleted in Yalkos since an earlier import; Base reported it.
			// A project archived in Yalkos is not skipped as a whole: an
			// issue moved out of it takes comments in the project it is in
			// now, and addComments skips one in an archived project.
			for _, ch := range pp.Changed {
				pw.r.dropChanged(ch.PlaneID)
			}
			continue
		}
		pw.pp, pw.rep = pp, pw.r.project(pp.Key)
		items := make(map[string]WorkItem, len(pp.Data.Items))
		for _, it := range pp.Data.Items {
			items[it.ID] = it
		}
		total := len(pp.Changed)
		for n, ch := range pp.Changed {
			if it, ok := items[ch.PlaneID]; ok {
				if err := pw.addComments(ctx, it, ch.Key); err != nil {
					return fmt.Errorf("project %s: %s: %w", pp.Key, ch.Key, err)
				}
			}
			if done := n + 1; done%progressEvery == 0 && done < total {
				progress(pp.Key, done, total)
			}
		}
		progress(pp.Key, total, total)
	}
	return nil
}

// nameChanged names the issues changed in Plane by their current Yalkos
// keys, in p and its report: an issue renumbered on import, or moved
// or renumbered in Yalkos since, is listed as Yalkos shows it. One deleted in
// Yalkos keeps its Plane key. One in a project an earlier import created
// that is archived in Yalkos leaves the changed list and the project is
// listed as archived, as addComments does.
func nameChanged(ctx context.Context, db *q.Queries, p *Plan, ex *Existing) error {
	var ids []uuid.UUID
	for _, pp := range p.Projects {
		for _, ch := range pp.Changed {
			if id, ok := ex.mapped(kindIssue, ch.PlaneID); ok {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := db.ListIssuesByIDs(ctx, q.ListIssuesByIDsParams{Ids: ids, SeesAll: true})
	if err != nil {
		return fmt.Errorf("changed issues: %w", err)
	}
	current := make(map[uuid.UUID]string, len(rows))
	archived := map[uuid.UUID]string{}
	for _, row := range rows {
		current[row.Issue.ID] = issueKey(row.ProjectKey, int(row.Issue.Number))
		if ex.Archived[row.Issue.ProjectID] {
			archived[row.Issue.ID] = row.ProjectKey
		}
	}
	// The new keys by Plane id: a key that another issue now has is not
	// renamed twice.
	renamed := map[string]string{}
	for i := range p.Projects {
		pp := &p.Projects[i]
		pp.Changed = slices.DeleteFunc(pp.Changed, func(ch ChangedItem) bool {
			id, _ := ex.mapped(kindIssue, ch.PlaneID)
			projectKey, ok := archived[id]
			if ok && p.Report != nil {
				p.Report.archivedIssue(ch.PlaneID, projectKey)
			}
			return ok
		})
		for j := range pp.Changed {
			ch := &pp.Changed[j]
			id, _ := ex.mapped(kindIssue, ch.PlaneID)
			if k, ok := current[id]; ok && k != ch.Key {
				renamed[ch.PlaneID] = k
				ch.Key = k
			}
		}
	}
	if p.Report != nil {
		for i, c := range p.Report.ChangedInPlane {
			if k, ok := renamed[c.planeID]; ok {
				p.Report.ChangedInPlane[i].Key = k
			}
		}
	}
	return nil
}

// addComments adds the new comments of the imported work item it, named key.
func (pw *projectWriter) addComments(ctx context.Context, it WorkItem, key string) error {
	issueID, ok := pw.ex.mapped(kindIssue, it.ID)
	if !ok {
		return nil
	}
	row, err := pw.w.q.GetIssue(ctx, q.GetIssueParams{ID: issueID, SeesAll: true})
	if errors.Is(err, pgx.ErrNoRows) {
		pw.deletedIssue(it.ID, key)
		return nil
	} else if err != nil {
		return fmt.Errorf("get issue: %w", err)
	}
	project, err := pw.w.q.GetProject(ctx, q.GetProjectParams{ID: row.Issue.ProjectID, SeesAll: true})
	if err != nil {
		return fmt.Errorf("get project: %w", err)
	}
	if project.ArchivedAt != nil {
		pw.r.archivedIssue(it.ID, row.ProjectKey)
		return nil
	}

	comments, err := pw.c.Comments(ctx, pw.pp.Data.ID, it.ID)
	if err != nil {
		return err
	}
	live, _ := liveComments(comments)
	var added []Comment
	for _, cm := range live {
		if _, done := pw.ex.mapped(kindComment, cm.ID); !done {
			added = append(added, cm)
		}
	}
	out := &issueOutcome{key: key, unknown: map[string]int{}}
	created := orTime(it.CreatedAt, pw.w.now())
	files := pw.newFiles(it.ID, key, out)
	if err := pw.commentImages(ctx, files, added, created); err != nil {
		return err
	}
	bodies, err := pw.commentBodies(ctx, added, files, out)
	if err != nil {
		return err
	}

	gone, archived, projectKey := false, false, ""
	updated := it.UpdatedAt
	err = pw.w.inTx(ctx, pw.ex, func(tx *q.Queries, mapTo mapFunc) error {
		gone, archived = false, false
		row, err := tx.GetIssue(ctx, q.GetIssueParams{ID: issueID, SeesAll: true})
		if errors.Is(err, pgx.ErrNoRows) {
			gone = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("get issue: %w", err)
		}
		// The project the issue is in now is locked first, as every writer of
		// a project's issues does, then the issue: neither is archived, moved
		// or deleted until the commit.
		if err := lockWritable(ctx, tx, row.Issue.ProjectID); errors.Is(err, errArchived) {
			archived, projectKey = true, row.ProjectKey
			return nil
		} else if err != nil {
			return err
		}
		locked, err := tx.GetIssueForUpdate(ctx, issueID)
		if errors.Is(err, pgx.ErrNoRows) {
			gone = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock issue: %w", err)
		}
		if locked.Issue.ProjectID != row.Issue.ProjectID {
			// Moved while this waited: lock the new project instead.
			return kit.ErrStartOver
		}
		events, err := pw.insertComments(ctx, tx, mapTo, issueID, row.Issue.ProjectID, added, bodies, created)
		if err != nil {
			return err
		}
		if err := pw.insertFiles(ctx, tx, mapTo, issueID, files.files); err != nil {
			return err
		}
		if err := tx.SetImportMapUpdated(ctx, q.SetImportMapUpdatedParams{
			SourceUpdatedAt: &updated, SourceID: pw.w.source, Kind: kindIssue, PlaneID: it.ID,
		}); err != nil {
			return fmt.Errorf("record updated_at: %w", err)
		}
		return audit.RecordMany(ctx, tx, events)
	})
	if err != nil {
		return err
	}
	if gone {
		pw.deletedIssue(it.ID, key)
		return nil
	}
	if archived {
		pw.r.archivedIssue(it.ID, projectKey)
		return nil
	}
	pw.ex.Updated[it.ID] = updated
	out.comments, out.files = len(added), len(files.files)
	pw.apply(out)
	pw.r.commentsAdded(it.ID, key, len(added))
	return nil
}

// commentsAdded records the comments added to the changed issue with Plane
// id planeID, named key.
func (r *Report) commentsAdded(planeID, key string, n int) {
	for i := range r.ChangedInPlane {
		if r.ChangedInPlane[i].planeID == planeID {
			r.ChangedInPlane[i].CommentsAdded += n
			return
		}
	}
	r.ChangedInPlane = append(r.ChangedInPlane, ChangedIssue{Key: key, CommentsAdded: n, planeID: planeID})
}

// deletedIssue reports a changed issue deleted in Yalkos: listed as deleted
// under key, not as changed.
func (pw *projectWriter) deletedIssue(planeID, key string) {
	pw.r.Dropped.DeletedInYalkos = append(pw.r.Dropped.DeletedInYalkos, "issue "+key)
	pw.r.dropChanged(planeID)
}

// archivedIssue lists projectKey as archived and drops the changed issue with
// Plane id planeID from the changed list.
func (r *Report) archivedIssue(planeID, projectKey string) {
	if !slices.Contains(r.ArchivedInYalkos, projectKey) {
		r.ArchivedInYalkos = append(r.ArchivedInYalkos, projectKey)
	}
	r.dropChanged(planeID)
}

// dropChanged removes the issue with Plane id planeID from the changed list.
func (r *Report) dropChanged(planeID string) {
	r.ChangedInPlane = slices.DeleteFunc(r.ChangedInPlane, func(c ChangedIssue) bool { return c.planeID == planeID })
}
