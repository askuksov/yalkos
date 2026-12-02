package native

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
)

// gitEventsDefault is the page size of GitConnection.events when first is omitted.
const gitEventsDefault = 50

// GitConnection is the GraphQL GitConnection; repositories and events are
// read on demand.
type GitConnection struct {
	ID          string
	Name        string
	Provider    GitProvider
	Enabled     bool
	WebhookURL  string
	CreatedAt   time.Time
	LastEventAt *time.Time

	uid uuid.UUID
}

func (r *Resolver) gitConnectionOut(c gitlink.Connection) *GitConnection {
	return &GitConnection{
		ID: c.ID.String(), Name: c.Name, Provider: GitProvider(strings.ToUpper(string(c.Provider))), Enabled: c.Enabled,
		WebhookURL: r.Git.WebhookURL(c.ID), CreatedAt: c.CreatedAt, LastEventAt: c.LastEventAt, uid: c.ID,
	}
}

func gitItemsOut(in []gitlink.Item) []GitItem {
	out := make([]GitItem, 0, len(in))
	for _, it := range in {
		g := GitItem{
			ID: it.ID.String(), Kind: GitItemKind(strings.ToUpper(string(it.Kind))), Repository: it.Repository,
			RepositoryURL: it.RepositoryURL, Title: it.Title, URL: it.URL, At: it.At,
		}
		if it.Branch != "" {
			g.Branch = &it.Branch
		}
		if it.SHA != "" {
			g.Sha = &it.SHA
		}
		if it.Kind == gitlink.ItemPullRequest {
			n := it.Number
			st := GitPullRequestState(strings.ToUpper(string(it.State)))
			g.Number, g.State = &n, &st
		}
		if it.CI != nil {
			ci := &GitCi{Status: GitCIStatus(strings.ToUpper(string(it.CI.Status))), URL: it.CI.URL, Runs: []GitCIRun{}}
			for _, r := range it.CI.Runs {
				ci.Runs = append(ci.Runs, GitCIRun{Name: r.Name, Status: GitCIStatus(strings.ToUpper(string(r.Status))), URL: r.URL})
			}
			g.Ci = ci
		}
		out = append(out, g)
	}
	return out
}

func gitEventOut(e gitlink.Event) GitEvent {
	return GitEvent{
		ID: e.ID.String(), ReceivedAt: e.ReceivedAt, Event: e.Event, Repository: e.Repository,
		Status: GitEventStatus(strings.ToUpper(e.Status)), Error: e.Error,
	}
}
