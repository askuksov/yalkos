package gitlink

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/access"
	"github.com/askuksov/yalkos/internal/githost"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	// recordTimeout bounds recording a failure after the run's context ended.
	recordTimeout = 10 * time.Second

	maxTitle  = 500
	maxText   = 2000
	maxSHALen = 64
	maxBranch = 255
	// branchDigestLen is the hex characters of the digest a long branch name ends with.
	branchDigestLen = 11
)

// process applies a received event in one transaction. Whatever goes wrong
// marks the event failed with the reason; nothing is retried by itself.
func (s *Service) process(ctx context.Context, id uuid.UUID) error {
	// Mentions resolve in every project, as the workspace.
	ctx = access.WithViewer(ctx, access.System)
	err := s.inTx(ctx, func(tx *q.Queries) error { return s.apply(ctx, tx, id) })
	if err == nil {
		return nil
	}
	msg := cleanText(err.Error(), maxErrorText)
	now := s.opts.Now()
	// The run's context may be past its deadline or canceled by a stop: the
	// failure is still recorded, or the event would stay pending.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if ferr := s.q.FinishGitEvent(rctx, q.FinishGitEventParams{ID: id, Status: statusFailed, Error: &msg, Now: &now}); ferr != nil {
		return fmt.Errorf("mark git event failed: %w (after %v)", ferr, err)
	}
	return nil
}

// branchName is a branch name as stored. A name of up to maxBranch runes is
// kept as it is; a longer one is cut and ends with a digest of the whole name,
// so long names that share their start stay apart. Every use of a branch name
// as a key goes through it, so a pull request meets the row of its branch.
func branchName(s string) string {
	full := cleanText(s, math.MaxInt)
	runes := []rune(full)
	if len(runes) <= maxBranch {
		return full
	}
	sum := sha256.Sum256([]byte(full))
	return string(runes[:maxBranch-1-branchDigestLen]) + "~" + hex.EncodeToString(sum[:])[:branchDigestLen]
}

func (s *Service) apply(ctx context.Context, tx *q.Queries, id uuid.UUID) error {
	// The connection is locked before its event, the order Delete uses (the
	// connection, then its events by the cascade); the other way round the two
	// wait for each other.
	if _, err := tx.LockGitConnectionOfEvent(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted with its connection or by the cleanup
	} else if err != nil {
		return fmt.Errorf("lock git connection: %w", err)
	}
	e, err := tx.GetGitEventForApply(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted with its connection or by the cleanup
	}
	if err != nil {
		return fmt.Errorf("get git event: %w", err)
	}
	if e.Status != statusPending {
		return nil
	}
	p, ok := githost.Lookup(e.Provider)
	if !ok {
		return fmt.Errorf("unknown provider %q", e.Provider)
	}
	now := s.opts.Now()
	events, err := p.Parse(e.Event, e.Payload)
	if errors.Is(err, githost.ErrIgnored) {
		reason := cleanText(err.Error(), maxErrorText)
		return tx.FinishGitEvent(ctx, q.FinishGitEventParams{ID: id, Status: statusIgnored, Error: &reason, Now: &now})
	}
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return errors.New("payload has no events")
	}
	touched := s.newLiveTargets()
	for _, ev := range events {
		if err := s.applyEvent(ctx, tx, e.ConnectionID, p, ev, now, touched); err != nil {
			return err
		}
	}
	// The provider's name is the channel: a git change has no user.
	if err := touched.publish(ctx, tx, s.live, e.Provider); err != nil {
		return err
	}
	// The log names the repository of the first event.
	repoName := cleanText(events[0].Repo.FullName, maxTitle)
	return tx.FinishGitEvent(ctx, q.FinishGitEventParams{ID: id, Status: statusProcessed, Repository: &repoName, Now: &now})
}

// applyEvent stores one parsed event of a connection; now is the time of the
// whole apply. The issues and milestones linked to what it touches, before
// and after, go into touched.
func (s *Service) applyEvent(ctx context.Context, tx *q.Queries, connID uuid.UUID, p githost.Provider, ev githost.Event, now time.Time, touched *liveTargets) error {
	repoID, err := tx.UpsertGitRepository(ctx, q.UpsertGitRepositoryParams{
		ConnectionID: connID, ExternalID: cleanText(ev.Repo.ExternalID, maxTitle), FullName: cleanText(ev.Repo.FullName, maxTitle),
		Url: cleanText(ev.Repo.URL, maxText), Now: now,
	})
	if err != nil {
		return fmt.Errorf("upsert repository: %w", err)
	}
	a := applier{s: s, tx: tx, repo: repoID, repoURL: ev.Repo.URL, provider: p, now: now}
	objects := liveParams(repoID, ev)
	if err := touched.add(ctx, tx, objects); err != nil {
		return err
	}
	if err := a.store(ctx, ev); err != nil {
		return err
	}
	return touched.add(ctx, tx, objects)
}

// store writes one parsed event into the repository of a.
func (a applier) store(ctx context.Context, ev githost.Event) error {
	tx, repoID, now := a.tx, a.repo, a.now
	switch ev.Kind {
	case githost.KindPush, githost.KindBranchCreate:
		return a.push(ctx, ev)
	case githost.KindBranchDelete:
		return tx.DeleteGitBranch(ctx, q.DeleteGitBranchParams{RepositoryID: repoID, Name: branchName(ev.Branch), Now: &now})
	case githost.KindPullRequest:
		return a.pullRequest(ctx, ev.PR)
	case githost.KindCIRun:
		r := ev.Run
		params := q.UpsertGitCIRunParams{
			RepositoryID: repoID, ExternalID: cleanText(r.ExternalID, maxTitle), Name: cleanText(r.Name, maxTitle),
			Kind: string(cmp.Or(r.Kind, githost.CIKindRun)), Status: string(r.Status),
			CommitSha: cleanText(r.CommitSHA, maxSHALen), Url: cleanText(r.URL, maxText),
			SourceUpdatedAt: r.UpdatedAt,
		}
		if r.Legacy {
			return tx.UpsertGitCIRunLegacy(ctx, q.UpsertGitCIRunLegacyParams(params))
		}
		return tx.UpsertGitCIRun(ctx, params)
	}
	return fmt.Errorf("unknown event kind %d", ev.Kind)
}

type applier struct {
	s        *Service
	tx       *q.Queries
	repo     uuid.UUID
	repoURL  string
	provider githost.Provider
	now      time.Time // one reading of the clock for the whole apply
}

func (a applier) push(ctx context.Context, ev githost.Event) error {
	name, head := branchName(ev.Branch), cleanText(ev.HeadSHA, maxSHALen)
	branchID, err := a.tx.UpsertGitBranch(ctx, q.UpsertGitBranchParams{
		RepositoryID: a.repo, Name: name, HeadSha: head,
		Url: cleanText(a.provider.BranchURL(a.repoURL, ev.Branch), maxText), Now: a.now,
	})
	if err != nil {
		return fmt.Errorf("upsert branch: %w", err)
	}
	// A pull request event that came before the push holds an abbreviated head.
	if isFullSHA(head) {
		if err := a.tx.CompleteGitPullRequestHeads(ctx, q.CompleteGitPullRequestHeadsParams{RepositoryID: a.repo, Name: name, FullSha: head}); err != nil {
			return fmt.Errorf("complete pull request heads: %w", err)
		}
	}
	if err := a.link(ctx, target{branch: &branchID}, a.s.finder.Find(ev.Branch, SourceBranch)); err != nil {
		return err
	}
	for _, c := range ev.Commits {
		at := c.At
		if at.IsZero() {
			at = a.now
		}
		title, _, _ := strings.Cut(c.Message, "\n")
		id, err := a.tx.InsertGitCommit(ctx, q.InsertGitCommitParams{
			RepositoryID: a.repo, Sha: cleanText(c.SHA, maxSHALen), Title: cleanText(title, maxTitle),
			Url: cleanText(c.URL, maxText), Author: cleanText(c.Author, maxTitle), CommittedAt: at,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue // seen before: its links are already there
		}
		if err != nil {
			return fmt.Errorf("insert commit: %w", err)
		}
		if err := a.link(ctx, target{commit: &id}, a.s.finder.Find(c.Message, SourceCommit)); err != nil {
			return err
		}
	}
	return nil
}

func (a applier) pullRequest(ctx context.Context, pr *githost.PullRequest) error {
	cur, err := a.tx.GetGitPullRequestForUpdate(ctx, q.GetGitPullRequestForUpdateParams{RepositoryID: a.repo, Number: int32(pr.Number)})
	switch {
	case err == nil && cur.SourceUpdatedAt.After(pr.UpdatedAt):
		return nil // an older state than the stored one
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("get pull request: %w", err)
	}
	headBranch := branchName(pr.HeadBranch)
	headSHA, err := a.fullHeadSHA(ctx, headBranch, cleanText(pr.HeadSHA, maxSHALen))
	if err != nil {
		return err
	}
	id, err := a.tx.UpsertGitPullRequest(ctx, q.UpsertGitPullRequestParams{
		RepositoryID: a.repo, Number: int32(pr.Number), Title: cleanText(pr.Title, maxTitle), State: string(pr.State),
		HeadBranch: headBranch, HeadSha: headSHA, Url: cleanText(pr.URL, maxText),
		SourceUpdatedAt: pr.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("upsert pull request: %w", err)
	}
	// The links follow the current title, body and head branch.
	if err := a.tx.DeleteGitPullRequestLinks(ctx, &id); err != nil {
		return fmt.Errorf("delete pull request links: %w", err)
	}
	var ms []Mention
	ms = append(ms, a.s.finder.Find(pr.Title, SourcePRTitle)...)
	ms = append(ms, a.s.finder.Find(pr.Body, SourcePRBody)...)
	ms = append(ms, a.s.finder.Find(pr.HeadBranch, SourcePRBranch)...)
	return a.link(ctx, target{pr: &id}, ms)
}

const (
	// minHeadLen is the shortest head taken as the start of a commit: a shorter
	// one (an empty one included) is never completed.
	minHeadLen = 7
	// sha1Len and sha256Len are the lengths of a full commit hash.
	sha1Len   = 40
	sha256Len = 64
)

// isFullSHA tells a full commit hash, SHA-1 or SHA-256, from an abbreviated one.
func isFullSHA(s string) bool { return len(s) == sha1Len || len(s) == sha256Len }

// fullHeadSHA completes an abbreviated head of a pull request (Bitbucket
// writes 12 characters, CI statuses come with the full hash) from the stored
// branch it comes from: the branch's head when it starts with the given one.
// A full hash (SHA-1 or SHA-256), a head shorter than minHeadLen, an unknown
// branch or another commit leave the head as it is.
func (a applier) fullHeadSHA(ctx context.Context, branch, sha string) (string, error) {
	if len(sha) < minHeadLen || isFullSHA(sha) {
		return sha, nil
	}
	head, err := a.tx.GetGitBranchHead(ctx, q.GetGitBranchHeadParams{RepositoryID: a.repo, Name: branch})
	if errors.Is(err, pgx.ErrNoRows) {
		return sha, nil
	}
	if err != nil {
		return "", fmt.Errorf("get branch head: %w", err)
	}
	if strings.HasPrefix(head, sha) {
		return head, nil
	}
	return sha, nil
}

// target is the git object a link starts from: exactly one is set.
type target struct{ branch, commit, pr *uuid.UUID }

// link resolves mentions to issues, milestones and comments and links the
// object to each; mentions of nothing are dropped.
func (a applier) link(ctx context.Context, t target, ms []Mention) error {
	for _, m := range ms {
		p := q.InsertGitLinkParams{BranchID: t.branch, CommitID: t.commit, PullRequestID: t.pr, Source: string(m.Source), Now: a.now}
		var err error
		switch m.Kind {
		case MentionIssue:
			var row q.GetIssueByIdentifierRow
			// Git events act for the workspace: issues of every project resolve.
			row, err = a.tx.GetIssueByIdentifier(ctx, q.GetIssueByIdentifierParams{Key: m.Key, Number: int32(m.Number), SeesAll: true})
			p.IssueID = &row.Issue.ID
		case MentionComment:
			var id uuid.UUID
			id, err = a.tx.GitMentionComment(ctx, m.ID)
			p.CommentID = &id
		case MentionMilestone:
			var id uuid.UUID
			id, err = a.tx.GitMentionMilestone(ctx, m.ID)
			p.MilestoneID = &id
		}
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("resolve mention: %w", err)
		}
		if err := a.tx.InsertGitLink(ctx, p); err != nil {
			return fmt.Errorf("insert link: %w", err)
		}
	}
	return nil
}
