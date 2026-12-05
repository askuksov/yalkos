package gitlink

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/githost"
	"github.com/askuksov/yalkos/internal/store/q"
)

// ItemKind is the kind of a linked git object.
type ItemKind string

// Item kinds, in the order they are listed.
const (
	ItemPullRequest ItemKind = "pull_request"
	ItemBranch      ItemKind = "branch"
	ItemCommit      ItemKind = "commit"
)

var kindRank = map[ItemKind]int{ItemPullRequest: 0, ItemBranch: 1, ItemCommit: 2}

// CIRunInfo is the newest report of one workflow.
type CIRunInfo struct {
	Name   string
	Status githost.CIStatus
	URL    string
}

// CISummary is the CI of a commit: the worst status of its workflows, the
// link to that run, and every workflow.
type CISummary struct {
	Status githost.CIStatus
	URL    string
	Runs   []CIRunInfo
}

// Item is a branch, commit or pull request linked to an issue, milestone or
// comment. Number and State are set for pull requests; Branch for pull
// requests (head) and branches; SHA for commits and pull requests (head).
type Item struct {
	Kind                                          ItemKind
	ID                                            uuid.UUID
	Provider                                      Provider
	Repository, RepositoryURL, Title, Branch, SHA string
	URL                                           string
	Number                                        int
	State                                         githost.PRState
	At                                            time.Time
	CI                                            *CISummary
}

// worst first: the summary shows the first status of this list that occurs.
var ciOrder = []githost.CIStatus{githost.CIFailed, githost.CIRunning, githost.CIQueued, githost.CICanceled, githost.CIPassed, githost.CISkipped}

// DevelopmentForIssues returns the linked objects of each issue.
func (s *Service) DevelopmentForIssues(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]Item, error) {
	return s.development(ctx, q.GitLinkedObjectsParams{IssueIds: ids})
}

// DevelopmentForMilestones returns the objects that mention each milestone.
func (s *Service) DevelopmentForMilestones(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]Item, error) {
	return s.development(ctx, q.GitLinkedObjectsParams{MilestoneIds: ids})
}

// DevelopmentForComments returns the objects that mention each comment.
func (s *Service) DevelopmentForComments(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]Item, error) {
	return s.development(ctx, q.GitLinkedObjectsParams{CommentIds: ids})
}

type ciKey struct {
	repo uuid.UUID
	sha  string
}

func (s *Service) development(ctx context.Context, p q.GitLinkedObjectsParams) (map[uuid.UUID][]Item, error) {
	out := map[uuid.UUID][]Item{}
	if len(p.IssueIds)+len(p.MilestoneIds)+len(p.CommentIds) == 0 {
		return out, nil
	}
	// Empty arrays, not NULL: "= ANY (NULL)" would be unknown, which is fine,
	// but explicit empty arrays keep the plan simple.
	for _, a := range []*[]uuid.UUID{&p.IssueIds, &p.MilestoneIds, &p.CommentIds} {
		if *a == nil {
			*a = []uuid.UUID{}
		}
	}
	rows, err := s.q.GitLinkedObjects(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("list linked git objects: %w", err)
	}
	var repos []uuid.UUID
	var shas []string
	for _, r := range rows {
		if r.Kind != string(ItemBranch) && r.Sha != "" {
			repos, shas = append(repos, r.RepositoryID), append(shas, r.Sha)
		}
	}
	ci, err := s.ciSummaries(ctx, repos, shas)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		it := Item{
			Kind: ItemKind(r.Kind), ID: r.ObjectID, Provider: Provider(r.Provider), Repository: r.Repository, RepositoryURL: r.RepositoryUrl,
			Title: r.Title, Branch: r.Branch, SHA: r.Sha, URL: r.Url, Number: int(r.Number),
			State: githost.PRState(r.State), At: r.At,
		}
		if it.Kind != ItemBranch {
			it.CI = ci[ciKey{r.RepositoryID, r.Sha}]
		}
		out[r.TargetID] = append(out[r.TargetID], it)
	}
	for _, items := range out {
		slices.SortFunc(items, func(a, b Item) int {
			if d := kindRank[a.Kind] - kindRank[b.Kind]; d != 0 {
				return d
			}
			if c := b.At.Compare(a.At); c != 0 {
				return c
			}
			return slices.Compare(b.ID[:], a.ID[:])
		})
	}
	return out, nil
}

func (s *Service) ciSummaries(ctx context.Context, repos []uuid.UUID, shas []string) (map[ciKey]*CISummary, error) {
	out := map[ciKey]*CISummary{}
	if len(repos) == 0 {
		return out, nil
	}
	want := map[ciKey]bool{}
	for i := range repos {
		want[ciKey{repos[i], shas[i]}] = true
	}
	rows, err := s.q.GitCIRunsForCommits(ctx, q.GitCIRunsForCommitsParams{RepositoryIds: repos, Shas: shas})
	if err != nil {
		return nil, fmt.Errorf("list ci runs: %w", err)
	}
	for _, r := range rows {
		k := ciKey{r.RepositoryID, r.CommitSha}
		if !want[k] {
			continue
		}
		sum := out[k]
		if sum == nil {
			sum = &CISummary{}
			out[k] = sum
		}
		run := CIRunInfo{Name: r.Name, Status: githost.CIStatus(r.Status), URL: r.Url}
		sum.Runs = append(sum.Runs, run)
		if sum.Status == "" || slices.Index(ciOrder, run.Status) < slices.Index(ciOrder, sum.Status) {
			sum.Status, sum.URL = run.Status, run.URL
		}
	}
	return out, nil
}

// Repository is a repository a connection has received events of.
type Repository struct {
	ID            uuid.UUID
	FullName, URL string
	LastEventAt   *time.Time
}

// Repositories lists the repositories of a connection by name.
func (s *Service) Repositories(ctx context.Context, actor account.User, connID uuid.UUID) ([]Repository, error) {
	if err := authorize(actor); err != nil {
		return nil, err
	}
	rows, err := s.q.ListGitRepositories(ctx, connID)
	if err != nil {
		return nil, fmt.Errorf("list git repositories: %w", err)
	}
	out := make([]Repository, len(rows))
	for i, r := range rows {
		out[i] = Repository{ID: r.ID, FullName: r.FullName, URL: r.Url, LastEventAt: r.LastEventAt}
	}
	return out, nil
}

// Event is one entry of a connection's event log.
type Event struct {
	ID         uuid.UUID
	ReceivedAt time.Time
	Event      string
	Repository *string
	Status     string
	Error      *string
}

// maxEvents caps one read of the event log.
const maxEvents = 100

// Events lists the newest events of a connection, at most first (≤ 100).
func (s *Service) Events(ctx context.Context, actor account.User, connID uuid.UUID, first int) ([]Event, error) {
	if err := authorize(actor); err != nil {
		return nil, err
	}
	first = max(1, min(first, maxEvents))
	rows, err := s.q.ListGitEvents(ctx, q.ListGitEventsParams{ConnectionID: connID, MaxRows: int32(first)})
	if err != nil {
		return nil, fmt.Errorf("list git events: %w", err)
	}
	out := make([]Event, len(rows))
	for i, r := range rows {
		out[i] = Event{ID: r.ID, ReceivedAt: r.ReceivedAt, Event: r.Event, Repository: r.Repository, Status: r.Status, Error: r.Error}
	}
	return out, nil
}

// Event returns one entry of the event log.
func (s *Service) Event(ctx context.Context, actor account.User, id uuid.UUID) (Event, error) {
	if err := authorize(actor); err != nil {
		return Event{}, err
	}
	r, err := s.q.GetGitEvent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Event{}, kit.NotFoundError{Entity: "GitEvent"}
	}
	if err != nil {
		return Event{}, fmt.Errorf("get git event: %w", err)
	}
	return Event{ID: r.ID, ReceivedAt: r.ReceivedAt, Event: r.Event, Repository: r.Repository, Status: r.Status, Error: r.Error}, nil
}
