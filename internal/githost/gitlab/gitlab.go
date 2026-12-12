// Package gitlab reads GitLab webhooks.
package gitlab

import (
	"crypto/sha256"
	"crypto/subtle"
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

func init() { githost.Register("gitlab", Provider{}) }

// Provider implements githost.Provider for GitLab.
type Provider struct{}

// objectKind is the object_kind of the payload each handled event type must
// carry. Tag pushes and the other hooks are not handled.
var objectKind = map[string]string{
	"Push Hook":          "push",
	"Merge Request Hook": "merge_request",
	"Pipeline Hook":      "pipeline",
}

// pipelineStatus maps the status of a pipeline.
var pipelineStatus = map[string]githost.CIStatus{
	"created": githost.CIQueued, "waiting_for_resource": githost.CIQueued, "preparing": githost.CIQueued,
	"pending": githost.CIQueued, "scheduled": githost.CIQueued, "manual": githost.CIQueued,
	"running":  githost.CIRunning,
	"success":  githost.CIPassed,
	"failed":   githost.CIFailed,
	"canceled": githost.CICanceled, "canceling": githost.CICanceled,
	"skipped": githost.CISkipped,
}

// approvalActions are the merge request actions that only report an approval.
var approvalActions = map[string]bool{"approved": true, "unapproved": true, "approval": true, "unapproval": true}

// Verify compares X-Gitlab-Token with the secret. GitLab sends the secret
// token as it is; the signing token (webhook-signature) is not supported.
func (Provider) Verify(secret string, h http.Header, _ []byte) bool {
	token := h.Get("X-Gitlab-Token")
	if secret == "" || token == "" {
		return false
	}
	// Hashing first makes the compare take the same time for any token length.
	a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// DeliveryID returns Idempotency-Key, else webhook-id, else X-Gitlab-Event-UUID.
func (Provider) DeliveryID(h http.Header) string {
	for _, name := range []string{"Idempotency-Key", "webhook-id", "X-Gitlab-Event-UUID"} {
		if id := h.Get(name); id != "" {
			return id
		}
	}
	return ""
}

// EventType returns X-Gitlab-Event.
func (Provider) EventType(h http.Header) string { return h.Get("X-Gitlab-Event") }

// BranchURL is repoURL/-/tree/<branch>, each path segment escaped.
func (Provider) BranchURL(repoURL, branch string) string {
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.TrimSuffix(repoURL, "/") + "/-/tree/" + strings.Join(parts, "/")
}

// Handles reports the event types Parse reads.
func (Provider) Handles(eventType string) bool { _, ok := objectKind[eventType]; return ok }

// errMismatch: the event type header does not fit the body, so a body cannot
// be replayed as another kind of event.
var errMismatch = errors.New("event type does not match the payload")

type project struct {
	ID                int64  `json:"id"`
	PathWithNamespace string `json:"path_with_namespace"`
	WebURL            string `json:"web_url"`
}

func (p *project) repo() (githost.Repo, error) {
	if p == nil || p.ID == 0 || p.PathWithNamespace == "" {
		return githost.Repo{}, errors.New("payload has no project")
	}
	return githost.Repo{ExternalID: strconv.FormatInt(p.ID, 10), FullName: p.PathWithNamespace, URL: p.WebURL}, nil
}

type pushPayload struct {
	Ref         string `json:"ref"`
	After       string `json:"after"`
	CheckoutSHA string `json:"checkout_sha"`
	Commits     []struct {
		ID        string `json:"id"`
		Message   string `json:"message"`
		URL       string `json:"url"`
		Timestamp string `json:"timestamp"`
		Author    *struct {
			Name string `json:"name"`
		} `json:"author"`
	} `json:"commits"`
	Project *project `json:"project"`
}

type mrPayload struct {
	Project *project `json:"project"`
	Attrs   *struct {
		IID            int    `json:"iid"`
		Title          string `json:"title"`
		Description    string `json:"description"`
		State          string `json:"state"`
		Action         string `json:"action"`
		Draft          bool   `json:"draft"`
		WorkInProgress bool   `json:"work_in_progress"`
		SourceBranch   string `json:"source_branch"`
		URL            string `json:"url"`
		UpdatedAt      string `json:"updated_at"`
		LastCommit     *struct {
			ID string `json:"id"`
		} `json:"last_commit"`
	} `json:"object_attributes"`
}

type pipelinePayload struct {
	Project *project `json:"project"`
	Attrs   *struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		SHA        string `json:"sha"`
		Status     string `json:"status"`
		URL        string `json:"url"`
		CreatedAt  string `json:"created_at"`
		FinishedAt string `json:"finished_at"`
	} `json:"object_attributes"`
}

// Parse reads a payload of a handled event type: one event.
func (Provider) Parse(eventType string, body []byte) ([]githost.Event, error) {
	kind, ok := objectKind[eventType]
	if !ok {
		return nil, githost.Ignore(githost.ReasonEventNotHandled)
	}
	var head struct {
		ObjectKind string `json:"object_kind"`
	}
	if err := decode(body, &head); err != nil {
		return nil, err
	}
	if head.ObjectKind != kind {
		return nil, errMismatch
	}
	var (
		ev  githost.Event
		err error
	)
	switch kind {
	case "push":
		ev, err = parsePush(body)
	case "merge_request":
		ev, err = parseMR(body)
	default:
		ev, err = parsePipeline(body)
	}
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

// parseTime reads RFC 3339 and the two forms older GitLab versions write: a
// literal "UTC" ("2016-08-12 15:23:28 UTC") and a numeric offset
// ("2016-08-12 17:23:28 +0200"). Other zone names are not read: they are
// ambiguous.
func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05 UTC", "2006-01-02 15:04:05 -0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown time format %q", s)
}

func allZeros(sha string) bool { return sha != "" && strings.Trim(sha, "0") == "" }

func parsePush(body []byte) (githost.Event, error) {
	var p pushPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	repo, err := p.Project.repo()
	if err != nil {
		return githost.Event{}, err
	}
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok {
		return githost.Event{}, githost.Ignore("tag push") // tags and other refs
	}
	if allZeros(p.After) {
		return githost.Event{Kind: githost.KindBranchDelete, Repo: repo, Branch: branch}, nil
	}
	head := p.After
	if head == "" {
		head = p.CheckoutSHA
	}
	if head == "" {
		return githost.Event{}, errors.New("payload has no head commit")
	}
	ev := githost.Event{Kind: githost.KindPush, Repo: repo, Branch: branch, HeadSHA: head}
	for _, c := range p.Commits {
		var at time.Time
		if c.Timestamp != "" {
			if at, err = parseTime(c.Timestamp); err != nil {
				return githost.Event{}, err
			}
		}
		author := ""
		if c.Author != nil {
			author = githost.AuthorName(c.Author.Name)
		}
		ev.Commits = append(ev.Commits, githost.Commit{SHA: c.ID, Message: c.Message, URL: c.URL, Author: author, At: at})
	}
	return ev, nil
}

func parseMR(body []byte) (githost.Event, error) {
	var p mrPayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	a := p.Attrs
	if a == nil {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Project.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if approvalActions[a.Action] {
		return githost.Event{}, githost.Ignore("merge request approval")
	}
	if a.SourceBranch == "" {
		return githost.Event{}, errors.New("payload has no merge request source branch")
	}
	// A webhook may come without the last commit (a close or a merge): the
	// head stays empty, and the one stored before is kept.
	headSHA := ""
	if a.LastCommit != nil {
		headSHA = a.LastCommit.ID
	}
	updated, err := parseTime(a.UpdatedAt)
	if err != nil {
		return githost.Event{}, err
	}
	var state githost.PRState
	switch a.State {
	case "opened", "locked":
		state = githost.PROpen
		if a.Draft || a.WorkInProgress {
			state = githost.PRDraft
		}
	case "merged":
		state = githost.PRMerged
	case "closed":
		state = githost.PRClosed
	default:
		return githost.Event{}, githost.Ignore("merge request state " + a.State)
	}
	return githost.Event{Kind: githost.KindPullRequest, Repo: repo, PR: &githost.PullRequest{
		Number: a.IID, Title: a.Title, Body: a.Description, HeadBranch: a.SourceBranch, HeadSHA: headSHA,
		URL: a.URL, State: state, UpdatedAt: updated,
	}}, nil
}

func parsePipeline(body []byte) (githost.Event, error) {
	var p pipelinePayload
	if err := decode(body, &p); err != nil {
		return githost.Event{}, err
	}
	a := p.Attrs
	if a == nil {
		return githost.Event{}, errMismatch
	}
	repo, err := p.Project.repo()
	if err != nil {
		return githost.Event{}, err
	}
	if a.ID == 0 {
		return githost.Event{}, errors.New("payload has no pipeline")
	}
	status, ok := pipelineStatus[a.Status]
	if !ok {
		return githost.Event{}, githost.Ignore("pipeline status " + a.Status)
	}
	when := a.FinishedAt
	if when == "" {
		when = a.CreatedAt
	}
	updated, err := parseTime(when)
	if err != nil {
		return githost.Event{}, err
	}
	id := strconv.FormatInt(a.ID, 10)
	name := a.Name
	if name == "" {
		name = "Pipeline"
	}
	target := a.URL
	if target == "" {
		target = strings.TrimSuffix(repo.URL, "/") + "/-/pipelines/" + id
	}
	return githost.Event{Kind: githost.KindCIRun, Repo: repo, Run: &githost.CIRun{
		ExternalID: id, Name: name, CommitSHA: a.SHA, URL: target, Status: status, UpdatedAt: updated,
	}}, nil
}
