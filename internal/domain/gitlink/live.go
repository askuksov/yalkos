package gitlink

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/githost"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
)

// liveTarget is an issue or a milestone whose git objects an apply changed.
type liveTarget struct {
	issue, milestone uuid.UUID
}

// liveTargets collects, over one apply, the issues and milestones linked to
// the git objects its events touch: looked up before and after each event,
// so a link that goes away counts as well as one that comes. A nil
// *liveTargets (no publisher) collects nothing.
type liveTargets struct {
	order   []liveTarget
	project map[liveTarget]uuid.UUID
}

func (s *Service) newLiveTargets() *liveTargets {
	if s.live == nil {
		return nil
	}
	return &liveTargets{project: map[liveTarget]uuid.UUID{}}
}

// liveParams names the git objects ev touches in repository repo: its branch,
// its pull request and its commits, and the commit a CI run reports on, whose
// branches and pull requests are found by their head.
func liveParams(repo uuid.UUID, ev githost.Event) q.LiveGitTargetsParams {
	p := q.LiveGitTargetsParams{RepositoryID: repo, BranchNames: []string{}, PrNumbers: []int32{}, Shas: []string{}}
	addSHA := func(sha string) {
		if sha = cleanText(sha, maxSHALen); sha != "" {
			p.Shas = append(p.Shas, sha)
		}
	}
	switch ev.Kind {
	case githost.KindPush, githost.KindBranchCreate:
		p.BranchNames = append(p.BranchNames, branchName(ev.Branch))
		addSHA(ev.HeadSHA)
		for _, c := range ev.Commits {
			addSHA(c.SHA)
		}
	case githost.KindBranchDelete:
		p.BranchNames = append(p.BranchNames, branchName(ev.Branch))
	case githost.KindPullRequest:
		if ev.PR != nil {
			p.PrNumbers = append(p.PrNumbers, int32(ev.PR.Number))
		}
	case githost.KindCIRun:
		if ev.Run != nil {
			addSHA(ev.Run.CommitSHA)
		}
	}
	return p
}

// add looks up the issues and milestones linked to the objects of p.
func (t *liveTargets) add(ctx context.Context, tx *q.Queries, p q.LiveGitTargetsParams) error {
	if t == nil {
		return nil
	}
	rows, err := tx.LiveGitTargets(ctx, p)
	if err != nil {
		return fmt.Errorf("live git targets: %w", err)
	}
	for _, r := range rows {
		var k liveTarget
		switch {
		case r.IssueID != nil:
			k.issue = *r.IssueID
		case r.MilestoneID != nil:
			k.milestone = *r.MilestoneID
		default:
			continue
		}
		if _, ok := t.project[k]; !ok {
			t.order = append(t.order, k)
			t.project[k] = r.ProjectID
		}
	}
	return nil
}

// publish sends one gitlink event per collected issue and milestone, through
// the provider named via and without an actor.
func (t *liveTargets) publish(ctx context.Context, tx *q.Queries, pub live.Publisher, via string) error {
	if t == nil {
		return nil
	}
	for _, k := range t.order {
		e := live.Event{Kind: live.KindGitLink, Action: "update", ProjectIDs: []uuid.UUID{t.project[k]}, Via: via}
		if k.issue != uuid.Nil {
			e.ID, e.IssueID = k.issue, &k.issue
		} else {
			e.ID, e.MilestoneID = k.milestone, &k.milestone
		}
		if err := pub.Publish(ctx, tx, e); err != nil {
			return fmt.Errorf("publish git link: %w", err)
		}
	}
	return nil
}
