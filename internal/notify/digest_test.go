package notify_test

import (
	"testing"

	"github.com/askuksov/yalkos/internal/notify"
)

func TestLines(t *testing.T) {
	cases := []struct {
		name string
		e    notify.Event
		want string
	}{
		{"assigned", notify.Event{Kind: "assigned", Actor: "Anna", Via: "web"}, "Anna assigned you"},
		{"unassigned", notify.Event{Kind: "unassigned", Actor: "Anna"}, "Anna unassigned you"},
		{"mentioned", notify.Event{Kind: "mentioned", Actor: "Anna", Via: "api"}, "Anna via API mentioned you"},
		{"state via MCP", notify.Event{Kind: "state", Actor: "Bob", Via: "mcp", From: "Todo", To: "In Progress"}, "Bob via MCP changed state Todo → In Progress"},
		{"state via CLI", notify.Event{Kind: "state", Actor: "Bob", Via: "cli", From: "Todo", To: "Done"}, "Bob via CLI changed state Todo → Done"},
		{"comment", notify.Event{Kind: "comment", Actor: "Bob", Excerpt: "looks good"}, `Bob commented: "looks good"`},
		{"comment spans lines", notify.Event{Kind: "comment", Actor: "Bob", Excerpt: "one\n\ntwo   three"}, `Bob commented: "one two three"`},
		{"comment without text", notify.Event{Kind: "comment", Actor: "Bob"}, "Bob commented"},
		{"comment of spaces", notify.Event{Kind: "comment", Actor: "Bob", Via: "mcp", Excerpt: " \n\t "}, "Bob via MCP commented"},
		{"due soon", notify.Event{Kind: "due_soon", DueDate: "2026-12-23"}, "Due tomorrow (2026-12-23)"},
		{"overdue", notify.Event{Kind: "overdue", DueDate: "2026-12-22"}, "Overdue since 2026-12-22"},
		{"no actor", notify.Event{Kind: "assigned"}, "Someone assigned you"},
		{"unknown via", notify.Event{Kind: "assigned", Actor: "Anna", Via: "carrier pigeon"}, "Anna assigned you"},
		{"test", notify.Event{Kind: "test"}, "Test notification from Yalkos"},
		{"unknown kind", notify.Event{Kind: "weird", Actor: "Anna"}, "weird"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := notify.Line(c.e); got != c.want {
				t.Errorf("Line = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSubject(t *testing.T) {
	assigned := notify.Event{Kind: "assigned", Actor: "Anna"}
	state := notify.Event{Kind: "state", Actor: "Bob", From: "Todo", To: "Done"}
	issue := func(id string, events ...notify.Event) notify.IssueDigest {
		return notify.IssueDigest{Identifier: id, Title: "t", Events: events}
	}
	cases := []struct {
		name string
		d    notify.Digest
		want string
	}{
		{"one event", notify.Digest{Issues: []notify.IssueDigest{issue("YLK-14", assigned)}}, "YLK-14: Anna assigned you"},
		{"one issue", notify.Digest{Issues: []notify.IssueDigest{issue("YLK-14", assigned, state, state)}}, "3 updates in YLK-14"},
		{"many issues", notify.Digest{Issues: []notify.IssueDigest{
			issue("YLK-14", assigned, state, state), issue("YLK-15", assigned, state), issue("YLK-16", assigned), issue("YLK-17", state),
		}}, "7 updates in 4 issues"},
		{"cut digest counts the hidden issues", notify.Digest{More: 3, Issues: []notify.IssueDigest{
			issue("YLK-14", assigned), issue("YLK-15", assigned),
		}}, "2 updates in 5 issues"},
		{"totals of a capped digest", notify.Digest{More: 30, TotalEvents: 50, TotalIssues: 50, Issues: []notify.IssueDigest{
			issue("YLK-14", assigned), issue("YLK-15", assigned),
		}}, "50 updates in 50 issues"},
		{"totals of one issue", notify.Digest{TotalEvents: 4, TotalIssues: 1, Issues: []notify.IssueDigest{issue("YLK-14", assigned)}},
			"4 updates in YLK-14"},
		{"no identifier", notify.Digest{Issues: []notify.IssueDigest{issue("", notify.Event{Kind: "test"})}}, "Test notification from Yalkos"},
		// A subject is one header line: line breaks in names become spaces.
		{"actor name with a line break", notify.Digest{Issues: []notify.IssueDigest{
			issue("YLK-14", notify.Event{Kind: "assigned", Actor: "Anna\nSmith"}),
		}}, "YLK-14: Anna Smith assigned you"},
		{"state name with a line break", notify.Digest{Issues: []notify.IssueDigest{
			issue("YLK-14", notify.Event{Kind: "state", Actor: "Bob", From: "To\r\ndo", To: "In\nReview"}),
		}}, "YLK-14: Bob changed state To do → In Review"},
		{"identifier with a line break", notify.Digest{Issues: []notify.IssueDigest{issue("YLK-\n14", assigned, state)}}, "2 updates in YLK- 14"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := notify.Subject(c.d); got != c.want {
				t.Errorf("Subject = %q, want %q", got, c.want)
			}
		})
	}
}

func TestMoreLines(t *testing.T) {
	if got := notify.MoreText(10); got != "…and 10 more in your inbox" {
		t.Errorf("MoreText(10) = %q", got)
	}
	if got := notify.MoreText(0); got != "…and more in your inbox" {
		t.Errorf("MoreText(0) = %q", got)
	}
}
