// Package notify words notifications that leave the app: the digest of
// changes a person is told about by email or on a channel.
package notify

import (
	"strconv"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/mail"
)

// MaxIssues is the most issues one message lists; the rest is only counted.
const MaxIssues = 20

// lang is the language of the texts: the app is English only for now.
const lang = "en"

// Event is one change told to a person. Kind is the notification kind
// (assigned, unassigned, mentioned, comment, state, due_soon, overdue); From
// and To are state names, Excerpt the start of a comment as plain text and
// DueDate a date as YYYY-MM-DD.
type Event struct {
	Kind                       string
	Actor, Via                 string
	From, To, Excerpt, DueDate string
	At                         time.Time
}

// IssueDigest is the events of one issue. URL links to the issue.
type IssueDigest struct {
	Identifier, Title, URL string
	Events                 []Event
}

// Recipient is who a message is for. Channels that name the recipient (the
// generic webhook) send it along.
type Recipient struct {
	ID, Email, Name string
}

// Digest is what one message tells: events grouped by issue, newest issue
// first. More counts the issues left out of Issues. TotalEvents and
// TotalIssues, when set, count everything the digest was cut from, those
// left out included.
type Digest struct {
	Recipient                Recipient
	Issues                   []IssueDigest
	More                     int
	TotalEvents, TotalIssues int
	InboxURL, SettingsURL    string
}

// tr fills the catalog text of key. The catalog is embedded and tested, so a
// missing key is a bug: the key itself is shown instead of failing a send.
func tr(key string, vars map[string]string) string {
	s, err := mail.Translate(lang, key, vars)
	if err != nil {
		return key
	}
	return s
}

// actorName is the actor of an event, with the way the change was made.
func actorName(e Event) string {
	name := strings.TrimSpace(e.Actor)
	if name == "" {
		name = tr("notification.someone", nil)
	}
	switch e.Via {
	case "mcp", "api", "cli":
		return tr("notification.via."+e.Via, map[string]string{"actor": name})
	}
	return name
}

// Line words one event: "Anna assigned you", "Bob via MCP changed state Todo
// → In Progress", "Due tomorrow (2026-12-23)".
func Line(e Event) string {
	vars := map[string]string{
		"actor": actorName(e), "from": e.From, "to": e.To, "date": e.DueDate,
		"excerpt": strings.Join(strings.Fields(e.Excerpt), " "),
	}
	switch e.Kind {
	case "comment":
		// A comment of only an image or code has no text to quote.
		if vars["excerpt"] == "" {
			return tr("notification.comment.noexcerpt", vars)
		}
		return tr("notification.comment", vars)
	case "assigned", "unassigned", "mentioned", "state", "test":
		return tr("notification."+e.Kind, vars)
	case "due_soon", "overdue":
		key := "notification." + e.Kind
		if e.DueDate == "" {
			key += ".nodate"
		}
		return tr(key, vars)
	}
	return e.Kind
}

// Subject titles a digest: "YLK-14: Anna assigned you" for one event, "3
// updates in YLK-14" for one issue, "7 updates in 4 issues" otherwise. Issues
// left out of the digest count as issues; their events count only through
// TotalEvents. A subject is one line: runs of white space, line breaks in
// names included, become one space.
func Subject(d Digest) string { return strings.Join(strings.Fields(subject(d)), " ") }

func subject(d Digest) string {
	events := 0
	for _, is := range d.Issues {
		events += len(is.Events)
	}
	issues := len(d.Issues) + d.More
	if d.TotalEvents > 0 {
		events = d.TotalEvents
	}
	if d.TotalIssues > 0 {
		issues = d.TotalIssues
	}
	switch {
	case events == 1 && issues == 1:
		line := Line(d.Issues[0].Events[0])
		if d.Issues[0].Identifier == "" {
			return line
		}
		return tr("notification.subject.one", map[string]string{"identifier": d.Issues[0].Identifier, "line": line})
	case issues == 1 && len(d.Issues) == 1:
		return tr("notification.subject.issue", map[string]string{"count": strconv.Itoa(events), "identifier": d.Issues[0].Identifier})
	}
	return tr("notification.subject.issues", map[string]string{"count": strconv.Itoa(events), "issues": strconv.Itoa(issues)})
}

// MoreText words the end of a cut message: "…and 10 more in your inbox" for
// n issues left out, "…and more in your inbox" when n is zero (lines were cut
// to fit the limit).
func MoreText(n int) string {
	if n <= 0 {
		return tr("notification.more", nil)
	}
	return tr("notification.moreIssues", map[string]string{"count": strconv.Itoa(n)})
}
