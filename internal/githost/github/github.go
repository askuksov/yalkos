// Package github reads GitHub webhooks.
package github

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/githost"
)

func init() { githost.Register("github", Provider{}) }

// Provider implements githost.Provider for GitHub.
type Provider struct{}

// handled lists the event types Parse reads. A push already says whether a
// branch was created or deleted and carries its head, so create and delete
// events are left out. A ping is logged on receipt (see IsPing).
var handled = map[string]bool{"push": true, "pull_request": true, "workflow_run": true, "status": true}

// prActions are the pull request actions that change what Yalkos shows,
// except closed, which parsePR reads on its own: the merged flag of the body
// tells a merge from a plain close.
var prActions = map[string]bool{
	"opened": true, "edited": true, "reopened": true, "synchronize": true,
	"ready_for_review": true, "converted_to_draft": true,
}

// runStatus maps the status of a workflow run that has not completed.
var runStatus = map[string]githost.CIStatus{
	"queued": githost.CIQueued, "requested": githost.CIQueued, "waiting": githost.CIQueued, "pending": githost.CIQueued,
	"in_progress": githost.CIRunning,
}

// runConclusion maps the conclusion of a completed workflow run.
var runConclusion = map[string]githost.CIStatus{
	"success": githost.CIPassed,
	"failure": githost.CIFailed, "timed_out": githost.CIFailed, "startup_failure": githost.CIFailed,
	"cancelled": githost.CICanceled,
	"skipped":   githost.CISkipped, "neutral": githost.CISkipped,
	"action_required": githost.CIQueued, "stale": githost.CIQueued,
}

// commitState maps the state of a commit status.
var commitState = map[string]githost.CIStatus{
	"pending": githost.CIRunning, "success": githost.CIPassed, "failure": githost.CIFailed, "error": githost.CIFailed,
}

// Verify checks X-Hub-Signature-256 ("sha256=" + hex HMAC-SHA256 of the body).
func (Provider) Verify(secret string, h http.Header, body []byte) bool {
	return githost.VerifyHMAC(secret, h.Get("X-Hub-Signature-256"), body)
}

// DeliveryID returns X-GitHub-Delivery.
func (Provider) DeliveryID(h http.Header) string { return h.Get("X-GitHub-Delivery") }

// EventType returns X-GitHub-Event.
func (Provider) EventType(h http.Header) string { return h.Get("X-GitHub-Event") }

// BranchURL is repoURL/tree/<branch>, each path segment escaped.
func (Provider) BranchURL(repoURL, branch string) string {
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.TrimSuffix(repoURL, "/") + "/tree/" + strings.Join(parts, "/")
}

// Handles reports the event types Parse reads.
func (Provider) Handles(eventType string) bool { return handled[eventType] }

// IsPing reports a ping, which GitHub sends when a webhook is created or
// tested.
func (Provider) IsPing(eventType string) bool { return eventType == "ping" }

type repository struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	HTMLURL  string `json:"html_url"`
}

func (r *repository) repo() (githost.Repo, error) {
	if r == nil || r.ID == 0 || r.FullName == "" {
		return githost.Repo{}, errors.New("payload has no repository")
	}
	return githost.Repo{ExternalID: strconv.FormatInt(r.ID, 10), FullName: r.FullName, URL: r.HTMLURL}, nil
}

// errFormEncoded: the webhook is set to application/x-www-form-urlencoded,
// which wraps the JSON in a payload field.
var errFormEncoded = errors.New("content type must be application/json")

// errMismatch: the event type header (which is not signed) does not fit the
// signed body, so a body cannot be replayed as another kind of event.
var errMismatch = errors.New("event type does not match the payload")

type commit struct {
	ID        string    `json:"id"`
	Message   string    `json:"message"`
	URL       string    `json:"url"`
	Timestamp time.Time `json:"timestamp"`
	Author    *struct {
		Name     string `json:"name"`
		UserName string `json:"username"`
	} `json:"author"`
}

type pushPayload struct {
	Ref     string      `json:"ref"`
	After   string      `json:"after"`
	Deleted bool        `json:"deleted"`
	Commits []commit    `json:"commits"`
	Repo    *repository `json:"repository"`
}

type prPayload struct {
	Action      string `json:"action"`
	PullRequest *struct {
		Number  int        `json:"number"`
		State   string     `json:"state"`
		Title   string     `json:"title"`
		Body    string     `json:"body"`
		Draft   bool       `json:"draft"`
		HTMLURL string     `json:"html_url"`
		Merged  bool       `json:"merged"`
		Updated *time.Time `json:"updated_at"`
		Head    *struct {
			Ref string `json:"ref"`
			Sha string `json:"sha"`
		} `json:"head"`
	} `json:"pull_request"`
	Repo *repository `json:"repository"`
}

type runPayload struct {
	WorkflowRun *struct {
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		HeadSHA    string     `json:"head_sha"`
		Status     string     `json:"status"`
		Conclusion string     `json:"conclusion"`
		HTMLURL    string     `json:"html_url"`
		Updated    *time.Time `json:"updated_at"`
	} `json:"workflow_run"`
	Workflow *struct {
		Name string `json:"name"`
	} `json:"workflow"`
	Repo *repository `json:"repository"`
}

type statusPayload struct {
	SHA       string      `json:"sha"`
	State     string      `json:"state"`
	Context   string      `json:"context"`
	TargetURL string      `json:"target_url"`
	Updated   *time.Time  `json:"updated_at"`
	Repo      *repository `json:"repository"`
}

// Parse reads a payload of a handled event type: one event.
func (Provider) Parse(eventType string, body []byte) ([]githost.Event, error) {
	ev, err := parse(eventType, body)
	if err != nil {
		return nil, err
	}
	return []githost.Event{ev}, nil
}

func parse(eventType string, body []byte) (githost.Event, error) {
	switch eventType {
	case "push":
		return parsePush(body)
	case "pull_request":
		return parsePR(body)
	case "workflow_run":
		return parseWorkflowRun(body)
	case "status":
		return parseStatus(body)
	case "ping":
		// Receive logs pings without queuing them; this reads one queued
		// before it did.
		return githost.Event{}, githost.Ignore("ping")
	}
	return githost.Event{}, githost.Ignore(githost.ReasonEventNotHandled)
}

func decode(body []byte, v any) error {
	if bytes.HasPrefix(body, []byte("payload=")) {
		return errFormEncoded
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode payload: %w", err)
	}
	return nil
}

func parsePush(body []byte) (githost.Event, error) {
	var p pushPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	if p.After == "" || !strings.HasPrefix(p.Ref, "refs/") {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok {
		return githost.Event{}, githost.Ignore("tag push") // tags and other refs
	}
	if p.Deleted {
		return githost.Event{Kind: githost.KindBranchDelete, Repo: repo, Branch: branch}, nil
	}
	ev := githost.Event{Kind: githost.KindPush, Repo: repo, Branch: branch, HeadSHA: p.After}
	for _, c := range p.Commits {
		author := ""
		if c.Author != nil {
			author = githost.AuthorName(c.Author.Name)
			if author == "" {
				author = c.Author.UserName
			}
		}
		ev.Commits = append(ev.Commits, githost.Commit{SHA: c.ID, Message: c.Message, URL: c.URL, Author: author, At: c.Timestamp})
	}
	return ev, nil
}

func parsePR(body []byte) (githost.Event, error) {
	var p prPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	pr := p.PullRequest
	if pr == nil {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if pr.Head == nil || pr.Updated == nil {
		return githost.Event{}, errors.New("payload has no pull request head")
	}
	// The action only decides whether the event is read; the state is the one
	// of the pull request in the body (an edit of a merged pull request leaves
	// it merged).
	if p.Action == "" {
		return githost.Event{}, githost.Ignore("pull request without action")
	}
	if !prActions[p.Action] && p.Action != "closed" {
		return githost.Event{}, githost.Ignore("pull request action " + p.Action)
	}
	var state githost.PRState
	switch pr.State {
	case "open":
		state = githost.PROpen
		if pr.Draft {
			state = githost.PRDraft
		}
	case "closed":
		state = githost.PRClosed
		if pr.Merged {
			state = githost.PRMerged
		}
	default:
		return githost.Event{}, githost.Ignore("pull request state " + pr.State)
	}
	return githost.Event{Kind: githost.KindPullRequest, Repo: repo, PR: &githost.PullRequest{
		Number: pr.Number, Title: pr.Title, Body: pr.Body, HeadBranch: pr.Head.Ref, HeadSHA: pr.Head.Sha,
		URL: pr.HTMLURL, State: state, UpdatedAt: *pr.Updated,
	}}, nil
}

func parseWorkflowRun(body []byte) (githost.Event, error) {
	var p runPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	run := p.WorkflowRun
	if run == nil {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if run.ID == 0 || run.Updated == nil {
		return githost.Event{}, errors.New("payload has no workflow run")
	}
	// A status or conclusion that is not mapped is ignored on purpose: the run
	// keeps the last status it had.
	status, ok := runStatus[run.Status]
	if run.Status == "completed" {
		if status, ok = runConclusion[run.Conclusion]; !ok {
			return githost.Event{}, githost.Ignore("workflow run conclusion " + run.Conclusion)
		}
	} else if !ok {
		return githost.Event{}, githost.Ignore("workflow run status " + run.Status)
	}
	name := run.Name
	if name == "" && p.Workflow != nil {
		name = p.Workflow.Name
	}
	if name == "" {
		name = "Workflow"
	}
	return githost.Event{Kind: githost.KindCIRun, Repo: repo, Run: &githost.CIRun{
		ExternalID: strconv.FormatInt(run.ID, 10), Name: name, CommitSHA: run.HeadSHA,
		URL: run.HTMLURL, Status: status, UpdatedAt: *run.Updated,
	}}, nil
}

// parseStatus reads a commit status. Statuses of one commit and context are
// one run, so a later state replaces the earlier one.
func parseStatus(body []byte) (githost.Event, error) {
	var p statusPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	if p.SHA == "" || p.State == "" || p.Context == "" {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if p.Updated == nil {
		return githost.Event{}, errors.New("payload has no update time")
	}
	status, ok := commitState[p.State]
	if !ok {
		return githost.Event{}, githost.Ignore("status state " + p.State)
	}
	target := p.TargetURL
	if target == "" {
		target = strings.TrimSuffix(repo.URL, "/") + "/commit/" + p.SHA
	}
	return githost.Event{Kind: githost.KindCIRun, Repo: repo, Run: &githost.CIRun{
		ExternalID: "status:" + p.SHA + ":" + p.Context, Name: p.Context, CommitSHA: p.SHA,
		URL: target, Kind: githost.CIKindStatus, Status: status, UpdatedAt: *p.Updated,
	}}, nil
}
