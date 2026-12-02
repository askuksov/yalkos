package linear

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/vikstrous/dataloadgen"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/attachment"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/label"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/domain/webhook"
)

// loaders batch per-request lookups by id, so a list of N items costs one
// query per related entity type instead of N.
type loaders struct {
	users *dataloadgen.Loader[uuid.UUID, account.User]
	// By user id: live issues they created.
	createdIssues *dataloadgen.Loader[uuid.UUID, int]

	projects *dataloadgen.Loader[uuid.UUID, project.Project]
	states   *dataloadgen.Loader[uuid.UUID, project.State]
	// By project id: its states, member ids and number of live issues.
	projectStates  *dataloadgen.Loader[uuid.UUID, []project.State]
	projectMembers *dataloadgen.Loader[uuid.UUID, []uuid.UUID]
	projectIssues  *dataloadgen.Loader[uuid.UUID, int]

	issues *dataloadgen.Loader[uuid.UUID, issue.Issue]
	// By issue id: its sorted label ids and its files.
	issueLabels      *dataloadgen.Loader[uuid.UUID, []uuid.UUID]
	issueAttachments *dataloadgen.Loader[uuid.UUID, []attachment.Attachment]
	// By issue id: its linked branches, commits and pull requests.
	issueDevelopment *dataloadgen.Loader[uuid.UUID, []gitlink.Item]

	// Whole lists for relation filters, read once per request.
	allUsers    memo[[]account.User]
	allProjects memo[[]project.Project]
	allStates   memo[[]project.State]
	allLabels   memo[[]label.Label]
	workspace   memo[account.Workspace]

	milestones *dataloadgen.Loader[uuid.UUID, milestone.Milestone]
	// By milestone id: counts of its live issues.
	milestoneProgress *dataloadgen.Loader[uuid.UUID, milestone.Progress]

	// By webhook id: its newest failed deliveries.
	webhookFailures *dataloadgen.Loader[uuid.UUID, []webhook.Delivery]
}

type loadersKey struct{}

// loaderWait is how long a loader collects keys before it runs one batch.
// Tests widen it: a slow runner can need longer to reach every Load of a
// page, which splits the batch.
var loaderWait = time.Millisecond

func newLoaders(d Deps) *loaders {
	opt := dataloadgen.WithWait(loaderWait)
	return &loaders{
		users: dataloadgen.NewLoader(byID("User", func(ctx context.Context, ids []uuid.UUID) ([]account.User, error) {
			return d.Accounts.UsersByIDs(ctx, ids)
		}, func(u account.User) uuid.UUID { return u.ID }), opt),
		createdIssues: dataloadgen.NewLoader(mapped(d.Issues.CountByCreators), opt),
		projects: dataloadgen.NewLoader(byID("Project", func(ctx context.Context, ids []uuid.UUID) ([]project.Project, error) {
			return d.Projects.ByIDs(ctx, ids)
		}, func(p project.Project) uuid.UUID { return p.ID }), opt),
		states: dataloadgen.NewLoader(byID("State", func(ctx context.Context, ids []uuid.UUID) ([]project.State, error) {
			return d.Projects.StatesByIDs(ctx, ids)
		}, func(s project.State) uuid.UUID { return s.ID }), opt),
		projectStates:  dataloadgen.NewLoader(grouped(d.Projects.StatesByProjects), opt),
		projectMembers: dataloadgen.NewLoader(grouped(d.Projects.MemberIDsByProjects), opt),
		projectIssues:  dataloadgen.NewLoader(mapped(d.Issues.CountByProjects), opt),
		issues: dataloadgen.NewLoader(byID("Issue", func(ctx context.Context, ids []uuid.UUID) ([]issue.Issue, error) {
			return d.Issues.ByIDs(ctx, ids)
		}, func(i issue.Issue) uuid.UUID { return i.ID }), opt),
		issueLabels:      dataloadgen.NewLoader(grouped(d.Issues.LabelIDs), opt),
		issueAttachments: dataloadgen.NewLoader(grouped(d.Attachments.ByIssues), opt),
		issueDevelopment: dataloadgen.NewLoader(grouped(func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]gitlink.Item, error) {
			if d.Git == nil {
				return nil, nil
			}
			return d.Git.DevelopmentForIssues(ctx, ids)
		}), opt),
		milestones: dataloadgen.NewLoader(byID("Milestone", func(ctx context.Context, ids []uuid.UUID) ([]milestone.Milestone, error) {
			return d.Milestones.ByIDs(ctx, ids)
		}, func(m milestone.Milestone) uuid.UUID { return m.ID }), opt),
		milestoneProgress: dataloadgen.NewLoader(mapped(d.Milestones.Progress), opt),
		webhookFailures: dataloadgen.NewLoader(grouped(func(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]webhook.Delivery, error) {
			a, ok := authn.ActorFrom(ctx)
			if !ok {
				return nil, account.ErrUnauthenticated
			}
			return d.Webhooks.LatestFailures(ctx, a.User, ids)
		}), opt),
	}
}

// mapped adapts a fetch returning one value per key (zero value when absent).
func mapped[T any](fetch func(context.Context, []uuid.UUID) (map[uuid.UUID]T, error)) func(context.Context, []uuid.UUID) ([]T, []error) {
	return func(ctx context.Context, keys []uuid.UUID) ([]T, []error) {
		values := make([]T, len(keys))
		errs := make([]error, len(keys))
		byKey, err := fetch(ctx, keys)
		for i, k := range keys {
			if err != nil {
				errs[i] = err
				continue
			}
			values[i] = byKey[k]
		}
		return values, errs
	}
}

// grouped adapts a fetch returning lists per key; a key without rows gets an
// empty list.
func grouped[T any](fetch func(context.Context, []uuid.UUID) (map[uuid.UUID][]T, error)) func(context.Context, []uuid.UUID) ([][]T, []error) {
	return mapped(fetch)
}

// byID adapts a ByIDs-style fetch to a loader fetch; a missing id is NOT_FOUND.
func byID[T any](entity string, fetch func(context.Context, []uuid.UUID) ([]T, error), id func(T) uuid.UUID) func(context.Context, []uuid.UUID) ([]T, []error) {
	return func(ctx context.Context, keys []uuid.UUID) ([]T, []error) {
		values := make([]T, len(keys))
		errs := make([]error, len(keys))
		rows, err := fetch(ctx, keys)
		if err != nil {
			for i := range errs {
				errs[i] = err
			}
			return values, errs
		}
		found := make(map[uuid.UUID]T, len(rows))
		for _, r := range rows {
			found[id(r)] = r
		}
		for i, k := range keys {
			v, ok := found[k]
			if !ok {
				errs[i] = kit.NotFoundError{Entity: entity}
				continue
			}
			values[i] = v
		}
		return values, errs
	}
}

func withLoaders(d Deps, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), loadersKey{}, newLoaders(d))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func loadersFrom(ctx context.Context) *loaders {
	return ctx.Value(loadersKey{}).(*loaders)
}
