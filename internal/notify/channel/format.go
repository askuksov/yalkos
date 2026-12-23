package channel

import (
	"html"
	"strings"
	"unicode/utf8"

	"github.com/askuksov/yalkos/internal/notify"
)

// markup is how one kind of message writes text, links and emphasis, and how
// long it may be.
type markup struct {
	limit int
	// size measures a text against limit: characters or bytes.
	size func(string) int
	// escape makes plain text safe to put into the markup.
	escape func(string) string
	// link returns a link; nil means the format has none, and the address is
	// written on a line of its own.
	link func(text, url string) string
	bold func(string) string
}

func runes(s string) int   { return utf8.RuneCountInString(s) }
func bytesOf(s string) int { return len(s) }

var (
	discordMarkup = markup{
		limit: 2000, size: runes,
		escape: strings.NewReplacer(
			`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`,
			">", `\>`, "<", `\<`, "[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`,
		).Replace,
		link: func(text, url string) string {
			return "[" + text + "](" + strings.NewReplacer(")", "%29", " ", "%20").Replace(url) + ")"
		},
		bold: func(s string) string { return "**" + s + "**" },
	}
	// An "@" is followed by a word joiner, so that @channel or @here in a title
	// does not ping a Slack-compatible server (Mattermost, Rocket.Chat) that
	// reads mentions from plain text.
	slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "@", "@\u2060").Replace
	slackMarkup = markup{
		limit: 40000, size: runes, escape: slackEscape,
		link: func(text, url string) string {
			return "<" + strings.NewReplacer("&", "&amp;", "<", "%3C", ">", "%3E", "|", "%7C", " ", "%20").Replace(url) + "|" + text + ">"
		},
		bold: func(s string) string { return "*" + s + "*" },
	}
	// ntfy shows plain text; clients make the addresses links.
	ntfyMarkup = markup{
		limit: 4096, size: bytesOf, escape: func(s string) string { return s },
		bold: func(s string) string { return s },
	}
	telegramMarkup = markup{
		limit: 4096, size: runes, escape: html.EscapeString,
		link: func(text, url string) string { return `<a href="` + html.EscapeString(url) + `">` + text + `</a>` },
		bold: func(s string) string { return "<b>" + s + "</b>" },
	}
)

// singleLine makes a text one line: no line breaks, no runs of spaces.
func singleLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// capIssues is the digest as one message lists it: at most notify.MaxIssues
// issues, the others counted in More.
func capIssues(d notify.Digest) notify.Digest {
	if len(d.Issues) > notify.MaxIssues {
		d.More += len(d.Issues) - notify.MaxIssues
		d.Issues = d.Issues[:notify.MaxIssues]
	}
	return d
}

// lines writes a digest as the lines of a message: for each issue its
// heading, one bullet per event and, where the format has no links, its
// address. A blank line separates issues.
func (m markup) lines(d notify.Digest) []string {
	var out []string
	for i, is := range d.Issues {
		if i > 0 {
			out = append(out, "")
		}
		name, title := singleLine(is.Identifier), m.escape(singleLine(is.Title))
		switch {
		case name != "" && m.link != nil && is.URL != "":
			name = m.bold(m.link(m.escape(name), is.URL))
		case name != "":
			name = m.bold(m.escape(name))
		}
		if heading := strings.TrimSpace(name + " " + title); heading != "" {
			out = append(out, heading)
		}
		for _, e := range is.Events {
			out = append(out, "• "+m.escape(singleLine(notify.Line(e))))
		}
		if m.link == nil && is.URL != "" {
			out = append(out, is.URL)
		}
	}
	return out
}

// footer words the end of a message that does not list everything; n is the
// number of issues left out, or zero when only lines were cut.
func (m markup) footer(n int, inboxURL string) string {
	text := notify.MoreText(n)
	if inboxURL == "" {
		return m.escape(text)
	}
	if m.link == nil {
		return m.escape(text) + " " + inboxURL
	}
	return m.link(m.escape(text), inboxURL)
}

// render writes a digest as one message that fits the limit. When the issues
// are capped, or lines have to be cut to fit, whole lines are left out and
// the message ends by pointing to the inbox.
func (m markup) render(d notify.Digest) string {
	d = capIssues(d)
	lines := m.lines(d)
	join := func(lines []string, footer string) string {
		if footer != "" {
			lines = append(append([]string(nil), lines...), "", footer)
		}
		return strings.Join(lines, "\n")
	}
	var footer string
	if d.More > 0 {
		footer = m.footer(d.More, d.InboxURL)
	}
	if text := join(lines, footer); m.size(text) <= m.limit {
		return text
	}
	cut := m.footer(0, d.InboxURL)
	// One pass over the lines finds the longest prefix that fits with the
	// footer. A prefix of n lines, trailing blank ones dropped, is the kept
	// lines and their separators, then a blank line and the footer; with
	// nothing kept, a line break and the footer. The size only grows with n.
	budget := m.limit - m.size(cut)
	best, sum, kept := 0, 0, 0
	for n := 1; n < len(lines); n++ {
		line := lines[n-1]
		sum += m.size(line)
		if line != "" {
			kept = n
		}
		size := 1
		if kept > 0 {
			size = sum + (kept - 1) + 2
		}
		if size > budget {
			break
		}
		best = n
	}
	if best == 0 {
		// Not even the first line fits with the footer: only the footer is left.
		return cut
	}
	prefix := lines[:best]
	for len(prefix) > 0 && prefix[len(prefix)-1] == "" {
		prefix = prefix[:len(prefix)-1]
	}
	return join(prefix, cut)
}
