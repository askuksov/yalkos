// Package bitbucket reads Bitbucket Cloud webhooks.
package bitbucket

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/githost"
)

func init() { githost.Register("bitbucket", Provider{}) }

// Provider implements githost.Provider for Bitbucket Cloud.
type Provider struct{}

// Event keys by the kind of payload each carries. Other events (forks,
// comments, approvals) are not handled.
const (
	kindPush        = "push"
	kindPullRequest = "pullrequest"
	kindStatus      = "status"
)

var eventKinds = map[string]string{
	"repo:push":                  kindPush,
	"pullrequest:created":        kindPullRequest,
	"pullrequest:updated":        kindPullRequest,
	"pullrequest:fulfilled":      kindPullRequest,
	"pullrequest:rejected":       kindPullRequest,
	"repo:commit_status_created": kindStatus,
	"repo:commit_status_updated": kindStatus,
}

// prStates maps the state of a pull request; the event key must agree with it.
var prStates = map[string]struct {
	state githost.PRState
	keys  []string
}{
	"OPEN":       {githost.PROpen, []string{"pullrequest:created", "pullrequest:updated"}},
	"MERGED":     {githost.PRMerged, []string{"pullrequest:fulfilled"}},
	"DECLINED":   {githost.PRClosed, []string{"pullrequest:rejected"}},
	"SUPERSEDED": {githost.PRClosed, []string{"pullrequest:rejected"}},
}

// commitStatuses maps the state of a commit status.
var commitStatuses = map[string]githost.CIStatus{
	"INPROGRESS": githost.CIRunning,
	"SUCCESSFUL": githost.CIPassed,
	"FAILED":     githost.CIFailed,
	"STOPPED":    githost.CICanceled,
}

// Verify checks X-Hub-Signature, "sha256=<hex>" of the body.
func (Provider) Verify(secret string, h http.Header, body []byte) bool {
	return githost.VerifyHMAC(secret, h.Get("X-Hub-Signature"), body)
}

// DeliveryID returns X-Request-UUID.
func (Provider) DeliveryID(h http.Header) string { return h.Get("X-Request-UUID") }

// EventType returns X-Event-Key.
func (Provider) EventType(h http.Header) string { return h.Get("X-Event-Key") }

// Handles reports the event keys Parse reads.
func (Provider) Handles(eventType string) bool { _, ok := eventKinds[eventType]; return ok }

// BranchURL is repoURL/branch/<branch>, each path segment escaped.
func (Provider) BranchURL(repoURL, branch string) string {
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.TrimSuffix(repoURL, "/") + "/branch/" + strings.Join(parts, "/")
}

// errMismatch: the event key header does not fit the body, so a body cannot
// be replayed as another kind of event.
var errMismatch = errors.New("event type does not match the payload")

// links is the part of a "links" object the parser reads.
type links struct {
	HTML struct {
		Href string `json:"href"`
	} `json:"html"`
	Commit struct {
		Href string `json:"href"`
	} `json:"commit"`
}

type repository struct {
	UUID     string `json:"uuid"`
	FullName string `json:"full_name"`
	Links    links  `json:"links"`
}

func (r *repository) repo() (githost.Repo, error) {
	if r == nil || r.UUID == "" || r.FullName == "" {
		return githost.Repo{}, errors.New("payload has no repository")
	}
	return githost.Repo{ExternalID: r.UUID, FullName: r.FullName, URL: r.Links.HTML.Href}, nil
}

type author struct {
	Raw  string `json:"raw"`
	User *struct {
		DisplayName string `json:"display_name"`
	} `json:"user"`
}

// name is the author's name without the address: the part of "Name <mail>"
// before the address, else the account's display name.
func (a *author) name() string {
	if a == nil {
		return ""
	}
	if name := githost.AuthorName(a.Raw); name != "" {
		return name
	}
	if a.User != nil {
		return githost.AuthorName(a.User.DisplayName)
	}
	return ""
}

type ref struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	Target struct {
		Hash string `json:"hash"`
	} `json:"target"`
}

type change struct {
	New     *ref `json:"new"`
	Old     *ref `json:"old"`
	Commits []struct {
		Hash    string  `json:"hash"`
		Message string  `json:"message"`
		Date    string  `json:"date"`
		Author  *author `json:"author"`
		Links   links   `json:"links"`
	} `json:"commits"`
}

type pushPayload struct {
	Repository *repository `json:"repository"`
	Push       *struct {
		Changes []change `json:"changes"`
	} `json:"push"`
}

type prPayload struct {
	Repository  *repository `json:"repository"`
	PullRequest *struct {
		ID          int    `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
		State       string `json:"state"`
		Draft       bool   `json:"draft"`
		UpdatedOn   string `json:"updated_on"`
		Links       links  `json:"links"`
		Source      struct {
			Branch struct {
				Name string `json:"name"`
			} `json:"branch"`
			Commit struct {
				Hash string `json:"hash"`
			} `json:"commit"`
		} `json:"source"`
	} `json:"pullrequest"`
}

type statusPayload struct {
	Repository   *repository `json:"repository"`
	CommitStatus *struct {
		Name      string `json:"name"`
		State     string `json:"state"`
		Key       string `json:"key"`
		URL       string `json:"url"`
		CreatedOn string `json:"created_on"`
		UpdatedOn string `json:"updated_on"`
		Links     links  `json:"links"`
		Commit    *struct {
			Hash string `json:"hash"`
		} `json:"commit"`
	} `json:"commit_status"`
}

// Parse reads a payload of a handled event key: one event per branch change
// of a push, one event otherwise.
func (Provider) Parse(eventType string, body []byte) ([]githost.Event, error) {
	kind, ok := eventKinds[eventType]
	if !ok {
		return nil, githost.Ignore(githost.ReasonEventNotHandled)
	}
	switch kind {
	case kindPush:
		return parsePush(body)
	case kindPullRequest:
		ev, err := parsePullRequest(eventType, body)
		if err != nil {
			return nil, err
		}
		return []githost.Event{ev}, nil
	}
	ev, err := parseStatus(body)
	if err != nil {
		return nil, err
	}
	return []githost.Event{ev}, nil
}

func decode(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode payload: %w", err)
	}
	return nil
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("unknown time format %q", s)
	}
	return t, nil
}

func parsePush(body []byte) ([]githost.Event, error) {
	var p pushPayload
	if err := decode(body, &p); err != nil {
		return nil, err
	}
	if p.Push == nil {
		return nil, errMismatch
	}
	repo, err := p.Repository.repo()
	if err != nil {
		return nil, err
	}
	var events []githost.Event
	for _, c := range p.Push.Changes {
		// A deleted reference has no new state; tags and the references of
		// other kinds of repositories are not branches.
		r := c.New
		if r == nil {
			r = c.Old
		}
		if r == nil || r.Type != "branch" {
			continue
		}
		if r.Name == "" {
			return nil, errors.New("payload has a branch without name")
		}
		if c.New == nil {
			events = append(events, githost.Event{Kind: githost.KindBranchDelete, Repo: repo, Branch: r.Name})
			continue
		}
		if r.Target.Hash == "" {
			return nil, errors.New("payload has no head commit")
		}
		ev := githost.Event{Kind: githost.KindPush, Repo: repo, Branch: r.Name, HeadSHA: r.Target.Hash}
		for _, cm := range c.Commits {
			var at time.Time
			if cm.Date != "" {
				if at, err = parseTime(cm.Date); err != nil {
					return nil, err
				}
			}
			ev.Commits = append(ev.Commits, githost.Commit{
				SHA: cm.Hash, Message: cm.Message, URL: cm.Links.HTML.Href, Author: cm.Author.name(), At: at,
			})
		}
		events = append(events, ev)
	}
	if len(events) == 0 {
		return nil, githost.Ignore("tag push") // tags and other references only
	}
	return events, nil
}

func parsePullRequest(eventType string, body []byte) (githost.Event, error) {
	var p prPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	pr := p.PullRequest
	if pr == nil {
		return githost.Event{}, errMismatch
	}
	st, known := prStates[pr.State]
	if !known {
		return githost.Event{}, githost.Ignore("pull request state " + pr.State)
	}
	agrees := false
	for _, k := range st.keys {
		agrees = agrees || k == eventType
	}
	if !agrees {
		return githost.Event{}, githost.Ignore("pull request state " + pr.State + " under " + eventType)
	}
	repo, err := p.Repository.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if pr.ID == 0 || pr.Source.Branch.Name == "" || pr.Source.Commit.Hash == "" {
		return githost.Event{}, errors.New("payload has no pull request head")
	}
	updated, err := parseTime(pr.UpdatedOn)
	if err != nil {
		return githost.Event{}, err
	}
	state := st.state
	if state == githost.PROpen && pr.Draft {
		state = githost.PRDraft
	}
	return githost.Event{Kind: githost.KindPullRequest, Repo: repo, PR: &githost.PullRequest{
		Number: pr.ID, Title: pr.Title, Body: pr.Description, HeadBranch: pr.Source.Branch.Name,
		HeadSHA: pr.Source.Commit.Hash, URL: pr.Links.HTML.Href, State: state, UpdatedAt: updated,
	}}, nil
}

func parseStatus(body []byte) (githost.Event, error) {
	var p statusPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	cs := p.CommitStatus
	if cs == nil {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Repository.repo()
	if err != nil {
		return githost.Event{}, err
	}
	status, ok := commitStatuses[cs.State]
	if !ok {
		return githost.Event{}, githost.Ignore("commit status " + cs.State)
	}
	// The commit object is not on every example of the documentation; the link to the commit ends
	// with its hash.
	sha := ""
	if cs.Commit != nil {
		sha = cs.Commit.Hash
	}
	if sha == "" {
		href := strings.TrimSuffix(cs.Links.Commit.Href, "/")
		if last := href[strings.LastIndex(href, "/")+1:]; isCommitHash(last) {
			// Commit names are stored in lower case; the hash in a link may not be.
			sha = strings.ToLower(last)
		}
	}
	if sha == "" || cs.Key == "" {
		return githost.Event{}, errors.New("payload has no commit status")
	}
	when := cs.UpdatedOn
	if when == "" {
		when = cs.CreatedOn
	}
	updated, err := parseTime(when)
	if err != nil {
		return githost.Event{}, err
	}
	name := cs.Name
	if name == "" {
		name = cs.Key
	}
	return githost.Event{Kind: githost.KindCIRun, Repo: repo, Run: &githost.CIRun{
		ExternalID: sha + ":" + cs.Key, Name: name, CommitSHA: sha, URL: cs.URL,
		Kind: githost.CIKindStatus, Status: status, UpdatedAt: updated,
	}}, nil
}

// isCommitHash tells a hexadecimal commit hash of 7 to 64 characters (an
// abbreviated or a full SHA-1 or SHA-256 name) from any other path segment.
func isCommitHash(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}
