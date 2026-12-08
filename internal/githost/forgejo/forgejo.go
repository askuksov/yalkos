// Package forgejo reads Forgejo webhooks.
package forgejo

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

func init() { githost.Register("forgejo", Provider{}) }

// Provider implements githost.Provider for Forgejo.
type Provider struct{}

const zeroSHA = "0000000000000000000000000000000000000000"

var handled = map[string]bool{
	"push": true, "create": true, "delete": true, "pull_request": true, "pull_request_sync": true,
	"action_run_success": true, "action_run_failure": true, "action_run_recover": true,
	"workflow_run_waiting": true, "workflow_run_blocked": true, "workflow_run_running": true, "workflow_run_success": true,
	"workflow_run_failure": true, "workflow_run_cancelled": true, "workflow_run_skipped": true,
}

// workflowStatus maps the status of a Forgejo 17 workflow run.
var workflowStatus = map[string]githost.CIStatus{
	"waiting": githost.CIQueued, "blocked": githost.CIQueued, "running": githost.CIRunning, "success": githost.CIPassed,
	"failure": githost.CIFailed, "cancelled": githost.CICanceled, "skipped": githost.CISkipped,
}

// workflowActions are the actions of a workflow run payload.
var workflowActions = map[string]bool{"new_run_attempt": true, "run_status_changed": true, "run_completed": true}

// Verify checks X-Hub-Signature-256 ("sha256=" + hex HMAC-SHA256 of the body).
func (Provider) Verify(secret string, h http.Header, body []byte) bool {
	return githost.VerifyHMAC(secret, h.Get("X-Hub-Signature-256"), body)
}

// DeliveryID returns X-Forgejo-Delivery.
func (Provider) DeliveryID(h http.Header) string { return h.Get("X-Forgejo-Delivery") }

// EventType returns X-Forgejo-Event-Type (the precise name, such as
// pull_request_sync), falling back to X-Forgejo-Event.
func (Provider) EventType(h http.Header) string {
	if t := h.Get("X-Forgejo-Event-Type"); t != "" {
		return t
	}
	return h.Get("X-Forgejo-Event")
}

// BranchURL is repoURL/src/branch/<branch>, each path segment escaped.
func (Provider) BranchURL(repoURL, branch string) string {
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.TrimSuffix(repoURL, "/") + "/src/branch/" + strings.Join(parts, "/")
}

// Handles reports the event types Parse reads.
func (Provider) Handles(eventType string) bool { return handled[eventType] }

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
	Commits []commit    `json:"commits"`
	Repo    *repository `json:"repository"`
}

type refPayload struct {
	Sha        string      `json:"sha"`
	Ref        string      `json:"ref"`
	RefType    string      `json:"ref_type"`
	PusherType string      `json:"pusher_type"`
	Repo       *repository `json:"repository"`
}

// errFormEncoded: the webhook is set to application/x-www-form-urlencoded,
// which wraps the JSON in a payload field.
var errFormEncoded = errors.New("content type must be application/json")

// errMismatch: the event type header (which is not signed) does not fit the
// signed body, so a body cannot be replayed as another kind of event.
var errMismatch = errors.New("event type does not match the payload")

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

type actionPayload struct {
	Action string `json:"action"`
	Run    *struct {
		ID         int64       `json:"id"`
		Repo       *repository `json:"repository"`
		WorkflowID string      `json:"workflow_id"`
		CommitSHA  string      `json:"commit_sha"`
		Status     string      `json:"status"`
		HTMLURL    string      `json:"html_url"`
		Updated    time.Time   `json:"updated"`
	} `json:"run"`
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
	case "create", "delete":
		return parseRef(eventType, body)
	case "pull_request", "pull_request_sync":
		return parsePR(body)
	case "action_run_success", "action_run_failure", "action_run_recover":
		return parseRun(eventType, body)
	}
	if handled[eventType] && strings.HasPrefix(eventType, "workflow_run_") {
		return parseWorkflowRun(eventType, body)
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
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if p.After == "" || !strings.HasPrefix(p.Ref, "refs/") {
		return githost.Event{}, errMismatch
	}
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok {
		return githost.Event{}, githost.Ignore("tag push") // tags and other refs
	}
	if p.After == zeroSHA {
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

func parseRef(eventType string, body []byte) (githost.Event, error) {
	var p refPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	// A create payload carries the new head, a delete payload the pusher type.
	if p.RefType == "" || (eventType == "create") != (p.Sha != "") || (eventType == "delete") != (p.PusherType != "") {
		return githost.Event{}, errMismatch
	}
	// Older Forgejo sends the short name, Forgejo 17 the full ref.
	switch p.RefType {
	case "branch":
	case "tag":
		return githost.Event{}, githost.Ignore("tag " + eventType)
	default:
		return githost.Event{}, githost.Ignore("ref type " + p.RefType + " not handled")
	}
	branch := strings.TrimPrefix(p.Ref, "refs/heads/")
	if branch == "" {
		return githost.Event{}, githost.Ignore("branch ref missing")
	}
	if strings.HasPrefix(branch, "refs/") {
		return githost.Event{}, githost.Ignore("branch ref " + p.Ref + " not handled")
	}
	if eventType == "delete" {
		return githost.Event{Kind: githost.KindBranchDelete, Repo: repo, Branch: branch}, nil
	}
	return githost.Event{Kind: githost.KindBranchCreate, Repo: repo, Branch: branch, HeadSHA: p.Sha}, nil
}

func parsePR(body []byte) (githost.Event, error) {
	var p prPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	repo, err := p.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	pr := p.PullRequest
	if pr == nil || pr.Head == nil || pr.Updated == nil {
		return githost.Event{}, errors.New("payload has no pull request")
	}
	// The action only decides whether the event is read; the state is the one
	// of the pull request in the body (an edit of a merged pull request leaves
	// it merged).
	switch p.Action {
	case "":
		return githost.Event{}, githost.Ignore("pull request without action")
	case "opened", "edited", "reopened", "synchronized", "closed":
	default:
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

func parseRun(eventType string, body []byte) (githost.Event, error) {
	var p actionPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	if p.Run == nil {
		return githost.Event{}, errors.New("payload has no run")
	}
	repo, err := p.Run.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if "action_run_"+p.Action != eventType {
		return githost.Event{}, errMismatch
	}
	status := githost.CIPassed // success and recover
	if p.Action == "failure" {
		status = githost.CIFailed
	}
	return githost.Event{Kind: githost.KindCIRun, Repo: repo, Run: &githost.CIRun{
		ExternalID: strconv.FormatInt(p.Run.ID, 10), Name: p.Run.WorkflowID, CommitSHA: p.Run.CommitSHA,
		URL: p.Run.HTMLURL, Status: status, UpdatedAt: p.Run.Updated, Legacy: true,
	}}, nil
}

// parseWorkflowRun reads a Forgejo 17 workflow_run_<status> event: the same
// run object as an action run, with its current status, which must be the
// one the event type names.
func parseWorkflowRun(eventType string, body []byte) (githost.Event, error) {
	var p actionPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	if p.Run == nil {
		return githost.Event{}, errors.New("payload has no run")
	}
	repo, err := p.Run.Repo.repo()
	if err != nil {
		return githost.Event{}, err
	}
	status, ok := workflowStatus[p.Run.Status]
	if !ok || "workflow_run_"+p.Run.Status != eventType || !workflowActions[p.Action] {
		return githost.Event{}, errMismatch
	}
	return githost.Event{Kind: githost.KindCIRun, Repo: repo, Run: &githost.CIRun{
		ExternalID: strconv.FormatInt(p.Run.ID, 10), Name: p.Run.WorkflowID, CommitSHA: p.Run.CommitSHA,
		URL: p.Run.HTMLURL, Status: status, UpdatedAt: p.Run.Updated,
	}}, nil
}
