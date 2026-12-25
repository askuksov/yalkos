package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/store/q"
)

// dateLayout is how a due date is written in a notification's data.
const dateLayout = "2006-01-02"

// CheckDue notifies the people of the open issues that are due tomorrow or
// became overdue in the last 7 days, once per due date and kind: the assignee and the followers. The
// date is today in UTC. Each issue is handled in its own transaction, so a
// failure leaves the others done and the failed one to the next check.
func (s *Service) CheckDue(ctx context.Context) error {
	// Jobs act for the workspace; each recipient is checked on its own.
	ctx = access.WithViewer(ctx, access.System)
	now := s.opts.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	issues, err := s.q.DueIssues(ctx, today)
	if err != nil {
		return fmt.Errorf("due issues: %w", err)
	}
	if s.afterDueList != nil {
		s.afterDueList()
	}
	var failed error
	for _, is := range issues {
		if is.DueDate == nil {
			continue
		}
		if err := s.noticeDue(ctx, is, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.opts.Logger.Error("due date notification failed", slog.String("issue", is.ID.String()), slog.String("error", err.Error()))
			failed = fmt.Errorf("due date notification: %w", err)
		}
	}
	return failed
}

// noticeDue gives one issue's due notice, if it was not given yet.
func (s *Service) noticeDue(ctx context.Context, is q.DueIssuesRow, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		db := s.q.WithTx(tx)
		kind := Kind(is.Kind)
		due := is.DueDate.UTC()
		// The issue may have changed since it was listed: it is read again
		// under a lock, and left alone when it is no longer open or due then.
		cur, err := db.LockOpenDueIssue(ctx, is.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock issue: %w", err)
		}
		if cur.DueDate == nil || !cur.DueDate.Equal(*is.DueDate) {
			return nil
		}
		is.AssigneeID = cur.AssigneeID
		added, err := db.InsertDueNotice(ctx, q.InsertDueNoticeParams{IssueID: is.ID, DueDate: due, Kind: is.Kind})
		if err != nil {
			return fmt.Errorf("insert due notice: %w", err)
		}
		if added == 0 {
			return nil
		}
		followers, err := db.IssueFollowers(ctx, is.ID)
		if err != nil {
			return fmt.Errorf("issue followers: %w", err)
		}
		r := rules{followers: kind}
		people := append([]uuid.UUID(nil), followers...)
		if is.AssigneeID != nil {
			r.direct = []candidate{{*is.AssigneeID, kind}}
			people = append(people, *is.AssigneeID)
		}
		if len(people) == 0 {
			return nil
		}
		seeing := map[uuid.UUID]bool{}
		if err := addWhoCanSee(ctx, db, cur.ProjectID, seeing, people); err != nil {
			return err
		}
		activeIDs, err := db.ActiveUserIDs(ctx, people)
		if err != nil {
			return fmt.Errorf("active users: %w", err)
		}
		reaches, err := s.reaches(ctx, db, activeIDs)
		if err != nil {
			return err
		}
		active := make(map[uuid.UUID]bool, len(activeIDs))
		for _, u := range activeIDs {
			active[u] = true
		}
		chosen := choose(r, audience{
			followers: followers, active: active,
			canSee: func(user uuid.UUID) bool { return seeing[user] },
			wants:  func(user uuid.UUID, cat Category) bool { return reaches[user].wants(cat) },
		})
		if len(chosen) == 0 {
			return nil
		}
		data, err := json.Marshal(map[string]string{"due": due.Format(dateLayout)})
		if err != nil {
			return fmt.Errorf("encode notification data: %w", err)
		}
		return s.store(ctx, tx, db, stored{
			issueID: is.ID, at: now, chosen: chosen, reaches: reaches,
			data: map[Kind][]byte{kind: data},
		})
	})
}

// RunDue calls CheckDue and then RecoverStrandedBatches at once and then
// every interval until ctx is done, logging the errors.
func (s *Service) RunDue(ctx context.Context, every time.Duration, logger *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.CheckDue(ctx); err != nil && ctx.Err() == nil {
			logger.Error("due date check failed", slog.String("error", err.Error()))
		}
		if err := s.RecoverStrandedBatches(ctx); err != nil && ctx.Err() == nil {
			logger.Error("stranded notification batches recovery failed", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
