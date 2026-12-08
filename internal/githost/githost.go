// Package githost turns webhooks of git hostings into one normalized event.
// Each provider (a subpackage) verifies signatures and parses payloads; the
// rest of Yalkos only sees Event.
package githost

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Kind is what happened in the repository.
type Kind int

// Event kinds.
const (
	KindPush Kind = iota + 1
	KindBranchCreate
	KindBranchDelete
	KindPullRequest
	KindCIRun
)

// Repo identifies a repository; ExternalID is the hosting's own id, so a
// rename keeps it.
type Repo struct{ ExternalID, FullName, URL string }

// Commit is one commit of a push.
type Commit struct {
	SHA, Message, URL, Author string
	At                        time.Time
}

// PRState is the state of a pull request.
type PRState string

// Pull request states.
const (
	PROpen   PRState = "open"
	PRDraft  PRState = "draft"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

// PullRequest is the state of a pull request after the event.
type PullRequest struct {
	Number                                int
	Title, Body, HeadBranch, HeadSHA, URL string
	State                                 PRState
	UpdatedAt                             time.Time
}

// CIStatus is the status of a CI run.
type CIStatus string

// CI statuses.
const (
	CIQueued   CIStatus = "queued"
	CIRunning  CIStatus = "running"
	CIPassed   CIStatus = "passed"
	CIFailed   CIStatus = "failed"
	CICanceled CIStatus = "canceled"
	CISkipped  CIStatus = "skipped"
)

// CIKind tells a workflow run from a commit status. A status and a run may
// have the same name, so they are reported apart.
type CIKind string

// The kinds of CI report.
const (
	CIKindRun    CIKind = "run"
	CIKindStatus CIKind = "status"
)

// CIRun is a run of a CI workflow on a commit, or a status a CI system set on
// it (see Kind; empty means a run). Legacy marks a report of an older, coarser
// kind (Forgejo's action run events): it does not replace a report of the same
// time.
type CIRun struct {
	ExternalID, Name, CommitSHA, URL string
	Kind                             CIKind
	Status                           CIStatus
	UpdatedAt                        time.Time
	Legacy                           bool
}

// Event is a parsed webhook. Branch and HeadSHA are set for pushes and branch
// events; Commits for pushes; PR for pull requests; Run for CI runs.
type Event struct {
	Kind            Kind
	Repo            Repo
	Branch, HeadSHA string
	Commits         []Commit
	PR              *PullRequest
	Run             *CIRun
}

// AuthorName returns the name part of a commit author string: what precedes
// the first "<" ("Name <mail>"), trimmed. A name that is itself an address
// gives "", so an email is never stored.
func AuthorName(raw string) string {
	name, _, _ := strings.Cut(raw, "<")
	name = strings.TrimSpace(name)
	if strings.Contains(name, "@") {
		return ""
	}
	return name
}

// ErrIgnored marks a well-formed event Yalkos has nothing to do with (a tag,
// a pull request label change).
var ErrIgnored = errors.New("event not handled")

type ignored struct{ reason string }

func (e ignored) Error() string { return e.reason }
func (ignored) Unwrap() error   { return ErrIgnored }

// ReasonEventNotHandled is the reason of an ignored event whose type no
// provider reads.
const ReasonEventNotHandled = "event type not handled"

// Ignore returns an error that wraps ErrIgnored and carries why the event
// has no effect; the reason is shown in the event log.
func Ignore(reason string) error { return ignored{reason} }

// Provider reads the webhooks of one kind of hosting.
type Provider interface {
	// Verify checks the signature of body against secret.
	Verify(secret string, h http.Header, body []byte) bool
	// DeliveryID is the hosting's id of the delivery ("" when absent).
	DeliveryID(h http.Header) string
	// EventType is the hosting's name of the event.
	EventType(h http.Header) string
	// Handles reports whether Parse understands the event type.
	Handles(eventType string) bool
	// Parse reads a payload into the events it carries: one for most
	// payloads, several when one payload carries several changes (a
	// Bitbucket push). An error wrapping ErrIgnored (see Ignore) marks events
	// without effect; a nil error comes with at least one event.
	Parse(eventType string, body []byte) ([]Event, error)
	// BranchURL is the web page of a branch of the repository at repoURL.
	BranchURL(repoURL, branch string) string
}

// Pinger is implemented by a provider whose hosting sends a ping to check a
// webhook. A verified ping does not count against the hourly event budget: it
// is logged as ignored and never parsed.
type Pinger interface {
	IsPing(eventType string) bool
}

var (
	mu        sync.RWMutex
	providers = map[string]Provider{}
)

// Register makes a provider available under name; a provider package calls
// it from init.
func Register(name string, p Provider) {
	mu.Lock()
	defer mu.Unlock()
	providers[name] = p
}

// Unregister removes the provider registered under name; tests use it to put
// the registry back.
func Unregister(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(providers, name)
}

// Lookup returns the provider registered under name.
func Lookup(name string) (Provider, bool) {
	mu.RLock()
	defer mu.RUnlock()
	p, ok := providers[name]
	return p, ok
}
